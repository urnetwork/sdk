// The WASI host of Go apps in a web engine (sidecar DESIGN-COMPUTE.md section 58, CO-193 and CO-194): the part of
// wasi_snapshot_preview1 that Go's wasip1 port calls, over files in memory. The phones' hidden web view and ur.io's
// frame run the same file, and so does Node in the tests.
//
// A program sees its own memory, the files it was given and what it writes, a clock, random bytes, its arguments, and
// two outputs. There is no other file, no network and no environment but what the caller names. Nothing here waits: the
// one call that does, poll_oneoff on a clock, spins, since a web engine lends a Worker no way to sleep. Go apps never
// reach it, their timers are the bridge's (bridge.mjs); ordinary wasip1 programs that call time.Sleep do.
//
// One host serves one instance and is used from one thread.

export const Errno = {
  success: 0,
  tooBig: 1,
  badFile: 8,
  exists: 20,
  fault: 21,
  tooLargeFile: 22,
  invalid: 28,
  isDirectory: 31,
  nameTooLong: 37,
  noEntry: 44,
  noSpace: 51,
  notDirectory: 54,
  notEmpty: 55,
  notSupported: 58,
  notPermitted: 63,
  seekPipe: 70,
  notCapable: 76,
};

const FILE_TYPE_CHARACTER = 2;
const FILE_TYPE_DIRECTORY = 3;
const FILE_TYPE_REGULAR = 4;

const OPEN_CREATE = 1;
const OPEN_DIRECTORY = 2;
const OPEN_EXCLUSIVE = 4;
const OPEN_TRUNCATE = 8;

const FD_APPEND = 1;

const RIGHT_FD_READ = 1n << 1n;
const RIGHT_FD_WRITE = 1n << 6n;
const ALL_RIGHTS = (1n << 32n) - 1n;

const TIME_ACCESS = 1;
const TIME_ACCESS_NOW = 2;
const TIME_MODIFY = 4;
const TIME_MODIFY_NOW = 8;

const RANDOM_CHUNK_BYTE_COUNT = 65536;
const MAX_NAME_BYTE_COUNT = 255;
const MAX_PATH_BYTE_COUNT = 4096;
const MAX_OPEN_FILE_COUNT = 1024;
const MIN_FILE_CAPACITY = 4096;

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder();

// Ends the program: thrown through the module's frames by proc_exit, and caught by whoever called it.
export class ProgramExit extends Error {
  constructor(code) {
    super(`exit ${code}`);
    this.name = "ProgramExit";
    this.code = code;
  }
}

// A refusal of one call, turned into its errno at the edge.
class WasiError extends Error {
  constructor(errno) {
    super(`errno ${errno}`);
    this.errno = errno;
  }
}

// The files of one program. Their bytes together never pass `maxByteCount`, and there are at most `maxEntryCount`
// of them, since they live in the engine's memory and not in the program's own.
export class MemoryFiles {
  constructor({ maxByteCount = 256 * 1024 * 1024, maxEntryCount = 65536 } = {}) {
    this.maxByteCount = maxByteCount;
    this.maxEntryCount = maxEntryCount;
    this.byteCount = 0;
    this.entryCount = 0;
    this.nextInode = 1n;
    this.root = this.newDirectory();
  }

  newDirectory() {
    return { inode: this.nextInode++, entries: new Map(), modified: currentTime() };
  }

  newFile(bytes = new Uint8Array(0)) {
    this.reserve(bytes.byteLength);
    return { inode: this.nextInode++, bytes, size: bytes.byteLength, modified: currentTime(), openCount: 0, removed: false, given: false };
  }

  // Counts bytes that a file takes or, when negative, gives back.
  reserve(byteCount) {
    if (0 < byteCount && this.maxByteCount < this.byteCount + byteCount) {
      throw new WasiError(Errno.noSpace);
    }
    this.byteCount += byteCount;
  }

  // Puts bytes at an absolute path and makes the directories above it. The caller keeps them: the program's first write
  // to the file copies them.
  write(path, bytes) {
    const names = splitPath(path);
    const name = names.pop();
    if (name === undefined) {
      throw new Error(`no file name in ${path}`);
    }
    let directory = this.root;
    for (const parent of names) {
      let next = directory.entries.get(parent);
      if (!next) {
        next = this.newDirectory();
        this.add(directory, parent, next);
      }
      if (!next.entries) {
        throw new Error(`${parent} in ${path} is a file`);
      }
      directory = next;
    }
    if (directory.entries.has(name)) {
      throw new Error(`${path} is there already`);
    }
    const file = this.newFile(bytes);
    file.given = true;
    this.add(directory, name, file);
  }

  makeDirectory(path) {
    let directory = this.root;
    for (const name of splitPath(path)) {
      let next = directory.entries.get(name);
      if (!next) {
        next = this.newDirectory();
        this.add(directory, name, next);
      }
      directory = next;
    }
  }

  // The bytes of the file at an absolute path, or null where there is none. A view, not a copy.
  read(path) {
    let node = this.root;
    for (const name of splitPath(path)) {
      node = node.entries?.get(name);
      if (!node) {
        return null;
      }
    }
    return node.entries ? null : node.bytes.subarray(0, node.size);
  }

  add(directory, name, node) {
    if (this.maxEntryCount <= this.entryCount) {
      throw new WasiError(Errno.noSpace);
    }
    this.entryCount += 1;
    directory.entries.set(name, node);
    directory.modified = currentTime();
  }

  // Takes the name out of the directory. A file that is still open keeps its bytes, and they count, until it is closed.
  remove(directory, name) {
    const node = directory.entries.get(name);
    directory.entries.delete(name);
    directory.modified = currentTime();
    this.entryCount -= 1;
    if (!node.entries) {
      node.removed = true;
      this.release(node);
    }
  }

  // Gives back what a file took, once it has no name and nobody has it open.
  release(file) {
    if (file.removed && file.openCount === 0) {
      this.reserve(-file.bytes.byteLength);
      file.bytes = new Uint8Array(0);
      file.size = 0;
    }
  }

  // Sets the file's length; new bytes are zero.
  resize(file, size) {
    if (file.bytes.byteLength < size) {
      const capacity = Math.max(size, MIN_FILE_CAPACITY, Math.min(file.bytes.byteLength * 2, file.bytes.byteLength + 16 * 1024 * 1024));
      this.grow(file, this.maxByteCount < this.byteCount + capacity - file.bytes.byteLength ? size : capacity);
    } else if (size < file.size) {
      this.own(file);
      file.bytes.fill(0, size, file.size);
    }
    file.size = size;
    file.modified = currentTime();
  }

  grow(file, capacity) {
    if (this.maxByteCount < capacity) {
      throw new WasiError(Errno.noSpace);
    }
    this.reserve(capacity - file.bytes.byteLength);
    const bytes = new Uint8Array(capacity);
    bytes.set(file.bytes.subarray(0, file.size));
    file.bytes = bytes;
    file.given = false;
  }

  // Makes the bytes the program's own before it changes them.
  own(file) {
    if (file.given) {
      file.bytes = file.bytes.slice();
      file.given = false;
    }
  }
}

function currentTime() {
  return BigInt(Date.now()) * 1000000n;
}

function splitPath(path) {
  return path.split("/").filter((name) => name !== "" && name !== ".");
}

export class WasiHost {
  // `output(stream, bytes)` gets a copy of what the program writes to 1 or 2.
  constructor({ args = [], environment = [], files = new MemoryFiles(), output = () => {} } = {}) {
    this.args = args.map((value) => textEncoder.encode(`${value}\0`));
    this.environment = environment.map((value) => textEncoder.encode(`${value}\0`));
    this.files = files;
    this.output = output;
    this.memory = null;
    this.buffer = null;
    this.descriptors = new Map([
      [0, { stream: 0, flags: 0, rights: RIGHT_FD_READ }],
      [1, { stream: 1, flags: 0, rights: RIGHT_FD_WRITE }],
      [2, { stream: 2, flags: 0, rights: RIGHT_FD_WRITE }],
      [3, { node: files.root, preopen: "/", flags: 0, rights: ALL_RIGHTS }],
    ]);
  }

  // The memory the module exports: set once it is instantiated and before anything of it is called.
  attach(memory) {
    this.memory = memory;
  }

  // Growing the memory detaches its old buffer, so both views follow it.
  refresh() {
    if (this.buffer !== this.memory.buffer) {
      this.buffer = this.memory.buffer;
      this.data = new DataView(this.buffer);
      this.bytes = new Uint8Array(this.buffer);
    }
  }

  // The bytes at a pointer of the module. A range outside of its memory is refused here, once for every call.
  range(pointer, byteCount) {
    const start = pointer >>> 0;
    const end = start + (byteCount >>> 0);
    if (this.bytes.byteLength < end) {
      throw new WasiError(Errno.fault);
    }
    return this.bytes.subarray(start, end);
  }

  setUint32(pointer, value) {
    this.data.setUint32(pointer >>> 0, value, true);
  }

  setUint64(pointer, value) {
    this.data.setBigUint64(pointer >>> 0, value, true);
  }

  // The import module, by name. Every function answers an errno; a pointer outside of the memory is EFAULT.
  imports() {
    const functions = {};
    for (const name of WASI_FUNCTION_NAMES) {
      const method = this[name].bind(this);
      functions[name] = (...values) => {
        this.refresh();
        try {
          return method(...values) ?? Errno.success;
        } catch (error) {
          if (error instanceof WasiError) {
            return error.errno;
          }
          if (error instanceof RangeError) {
            return Errno.fault;
          }
          throw error;
        }
      };
    }
    return functions;
  }

  descriptor(fd) {
    const descriptor = this.descriptors.get(fd >>> 0);
    if (!descriptor) {
      throw new WasiError(Errno.badFile);
    }
    return descriptor;
  }

  // An open file, not a stream or a directory.
  openFile(fd, right) {
    const descriptor = this.descriptor(fd);
    if (descriptor.stream !== undefined) {
      throw new WasiError(Errno.seekPipe);
    }
    if (descriptor.node.entries) {
      throw new WasiError(Errno.isDirectory);
    }
    if (right !== undefined && (descriptor.rights & right) === 0n) {
      throw new WasiError(Errno.badFile);
    }
    return descriptor;
  }

  openDirectory(fd) {
    const descriptor = this.descriptor(fd);
    if (!descriptor.node?.entries) {
      throw new WasiError(Errno.notDirectory);
    }
    return descriptor;
  }

  // The place a path names below an open directory: the directory it is in, its last name and what is there now. A
  // path that climbs out of the directory it starts from is refused, as WASI asks. The directory itself has no name.
  locate(fd, pathPointer, pathByteCount) {
    const start = this.openDirectory(fd);
    if (MAX_PATH_BYTE_COUNT < pathByteCount >>> 0) {
      throw new WasiError(Errno.nameTooLong);
    }
    const path = textDecoder.decode(this.range(pathPointer, pathByteCount));
    const names = path.split("/").filter((name) => name !== "" && name !== ".");
    if (path === "" || path.includes("\0")) {
      throw new WasiError(path === "" ? Errno.noEntry : Errno.invalid);
    }
    const above = [];
    let directory = null;
    let name = null;
    let node = start.node;
    for (const next of names) {
      if (!node) {
        throw new WasiError(Errno.noEntry);
      }
      if (!node.entries) {
        throw new WasiError(Errno.notDirectory);
      }
      if (next === "..") {
        if (above.length === 0) {
          throw new WasiError(Errno.notCapable);
        }
        node = above.pop();
        directory = null;
        name = null;
        continue;
      }
      if (MAX_NAME_BYTE_COUNT < next.length) {
        throw new WasiError(Errno.nameTooLong);
      }
      above.push(node);
      directory = node;
      name = next;
      node = node.entries.get(next);
    }
    if (node && !node.entries && path.endsWith("/")) {
      throw new WasiError(Errno.notDirectory);
    }
    return { directory, name, node };
  }

  // What a path names; it has to be there.
  existing(fd, pathPointer, pathByteCount) {
    const place = this.locate(fd, pathPointer, pathByteCount);
    if (!place.node) {
      throw new WasiError(Errno.noEntry);
    }
    return place;
  }

  writeList(list, countPointer, sizePointer) {
    this.setUint32(countPointer, list.length);
    this.setUint32(sizePointer, list.reduce((sum, value) => sum + value.byteLength, 0));
  }

  writeValues(list, pointersPointer, bufferPointer) {
    let at = bufferPointer >>> 0;
    list.forEach((value, index) => {
      this.setUint32((pointersPointer >>> 0) + index * 4, at);
      this.range(at, value.byteLength).set(value);
      at += value.byteLength;
    });
  }

  args_sizes_get(countPointer, sizePointer) {
    this.writeList(this.args, countPointer, sizePointer);
  }

  args_get(pointersPointer, bufferPointer) {
    this.writeValues(this.args, pointersPointer, bufferPointer);
  }

  environ_sizes_get(countPointer, sizePointer) {
    this.writeList(this.environment, countPointer, sizePointer);
  }

  environ_get(pointersPointer, bufferPointer) {
    this.writeValues(this.environment, pointersPointer, bufferPointer);
  }

  clock_time_get(clockId, precision, timePointer) {
    if (clockId === 0) {
      this.setUint64(timePointer, currentTime());
    } else if (clockId === 1) {
      this.setUint64(timePointer, monotonicTime());
    } else {
      return Errno.invalid;
    }
  }

  random_get(pointer, byteCount) {
    const bytes = this.range(pointer, byteCount);
    for (let at = 0; at < bytes.byteLength; at += RANDOM_CHUNK_BYTE_COUNT) {
      crypto.getRandomValues(bytes.subarray(at, at + RANDOM_CHUNK_BYTE_COUNT));
    }
  }

  proc_exit(code) {
    throw new ProgramExit(code >>> 0);
  }

  sched_yield() {}

  // Ready files answer at once. With clocks alone, this spins until the first is due: see the head of the file.
  poll_oneoff(subscriptionsPointer, eventsPointer, count, eventCountPointer) {
    if (count === 0) {
      return Errno.invalid;
    }
    const start = monotonicTime();
    const clocks = [];
    const ready = [];
    for (let index = 0; index < count; index += 1) {
      const at = (subscriptionsPointer >>> 0) + index * 48;
      const userData = this.data.getBigUint64(at, true);
      const kind = this.data.getUint8(at + 8);
      if (kind === 0) {
        const clockId = this.data.getUint32(at + 16, true);
        const timeout = this.data.getBigUint64(at + 24, true);
        const absolute = (this.data.getUint16(at + 40, true) & 1) !== 0;
        const now = clockId === 0 ? currentTime() : start;
        const wait = absolute ? (now < timeout ? timeout - now : 0n) : timeout;
        clocks.push({ userData, kind, errno: Errno.success, due: start + wait });
      } else {
        const known = this.descriptors.has(this.data.getUint32(at + 16, true));
        ready.push({ userData, kind, errno: known ? Errno.success : Errno.badFile });
      }
    }
    let events = ready;
    if (ready.length === 0) {
      const due = clocks.reduce((first, clock) => (clock.due < first ? clock.due : first), clocks[0].due);
      while (monotonicTime() < due);
      events = clocks.filter((clock) => clock.due <= due);
    } else {
      events = ready.concat(clocks.filter((clock) => clock.due <= start));
    }
    events.forEach((event, index) => {
      const at = (eventsPointer >>> 0) + index * 32;
      this.range(at, 32).fill(0);
      this.setUint64(at, event.userData);
      this.data.setUint16(at + 8, event.errno, true);
      this.data.setUint8(at + 10, event.kind);
    });
    this.setUint32(eventCountPointer, events.length);
  }

  fd_close(fd) {
    const { node } = this.descriptor(fd);
    this.descriptors.delete(fd >>> 0);
    if (node && !node.entries) {
      node.openCount -= 1;
      this.files.release(node);
    }
  }

  fd_sync(fd) {
    this.descriptor(fd);
  }

  fd_fdstat_get(fd, pointer) {
    const descriptor = this.descriptor(fd);
    this.range(pointer, 24).fill(0);
    this.data.setUint8(pointer >>> 0, fileType(descriptor));
    this.data.setUint16((pointer >>> 0) + 2, descriptor.flags, true);
    this.setUint64((pointer >>> 0) + 8, descriptor.rights);
    this.setUint64((pointer >>> 0) + 16, descriptor.rights);
  }

  fd_fdstat_set_flags(fd, flags) {
    this.descriptor(fd).flags = flags;
  }

  // Rights can only be given up.
  fd_fdstat_set_rights(fd, rights) {
    const descriptor = this.descriptor(fd);
    if ((BigInt.asUintN(64, rights) & ~descriptor.rights) !== 0n) {
      return Errno.notCapable;
    }
    descriptor.rights = BigInt.asUintN(64, rights);
  }

  fd_prestat_get(fd, pointer) {
    const descriptor = this.descriptor(fd);
    if (descriptor.preopen === undefined) {
      return Errno.badFile;
    }
    this.setUint32(pointer, 0);
    this.setUint32((pointer >>> 0) + 4, textEncoder.encode(descriptor.preopen).byteLength);
  }

  fd_prestat_dir_name(fd, pointer, byteCount) {
    const descriptor = this.descriptor(fd);
    if (descriptor.preopen === undefined) {
      return Errno.badFile;
    }
    const name = textEncoder.encode(descriptor.preopen);
    if (byteCount >>> 0 < name.byteLength) {
      return Errno.nameTooLong;
    }
    this.range(pointer, name.byteLength).set(name);
  }

  writeStat(pointer, node, type) {
    const at = pointer >>> 0;
    this.range(at, 64).fill(0);
    if (node) {
      this.setUint64(at + 8, node.inode);
      this.setUint64(at + 32, BigInt(node.entries ? 0 : node.size));
      this.setUint64(at + 40, node.modified);
      this.setUint64(at + 48, node.modified);
      this.setUint64(at + 56, node.modified);
    }
    this.data.setUint8(at + 16, type);
    this.setUint64(at + 24, 1n);
  }

  fd_filestat_get(fd, pointer) {
    const descriptor = this.descriptor(fd);
    this.writeStat(pointer, descriptor.node, fileType(descriptor));
  }

  path_filestat_get(fd, lookup, pathPointer, pathByteCount, pointer) {
    const { node } = this.existing(fd, pathPointer, pathByteCount);
    this.writeStat(pointer, node, node.entries ? FILE_TYPE_DIRECTORY : FILE_TYPE_REGULAR);
  }

  path_filestat_set_times(fd, lookup, pathPointer, pathByteCount, accessed, modified, flags) {
    const { node } = this.existing(fd, pathPointer, pathByteCount);
    if ((flags & (TIME_MODIFY | TIME_MODIFY_NOW)) === (TIME_MODIFY | TIME_MODIFY_NOW) ||
        (flags & (TIME_ACCESS | TIME_ACCESS_NOW)) === (TIME_ACCESS | TIME_ACCESS_NOW)) {
      return Errno.invalid;
    }
    if (flags & TIME_MODIFY) {
      node.modified = BigInt.asUintN(64, modified);
    } else if (flags & TIME_MODIFY_NOW) {
      node.modified = currentTime();
    }
  }

  fd_filestat_set_size(fd, size) {
    const descriptor = this.openFile(fd, RIGHT_FD_WRITE);
    if (size < 0n || BigInt(this.files.maxByteCount) < size) {
      return size < 0n ? Errno.invalid : Errno.tooLargeFile;
    }
    this.files.resize(descriptor.node, Number(size));
  }

  // The buffers of a call, as views of the module's memory.
  buffers(vectorsPointer, vectorCount) {
    const views = [];
    for (let index = 0; index < vectorCount >>> 0; index += 1) {
      const at = (vectorsPointer >>> 0) + index * 8;
      views.push(this.range(this.data.getUint32(at, true), this.data.getUint32(at + 4, true)));
    }
    return views;
  }

  // Copies the file's bytes from `position` on into the buffers, and answers how many.
  readFile(file, position, views) {
    let at = position;
    for (const view of views) {
      if (file.size <= at) {
        break;
      }
      const part = file.bytes.subarray(at, Math.min(at + view.byteLength, file.size));
      view.set(part);
      at += part.byteLength;
    }
    return at - position;
  }

  writeFile(file, position, views) {
    const byteCount = views.reduce((sum, view) => sum + view.byteLength, 0);
    if (byteCount === 0) {
      return 0;
    }
    if (this.files.maxByteCount < position + byteCount) {
      throw new WasiError(Errno.noSpace);
    }
    if (file.size < position + byteCount) {
      this.files.resize(file, position + byteCount);
    }
    this.files.own(file);
    file.modified = currentTime();
    let at = position;
    for (const view of views) {
      file.bytes.set(view, at);
      at += view.byteLength;
    }
    return byteCount;
  }

  fd_read(fd, vectorsPointer, vectorCount, countPointer) {
    // nothing is ever typed into a Go app: its input is at its end
    if (this.descriptor(fd).stream === 0) {
      this.setUint32(countPointer, 0);
      return Errno.success;
    }
    const descriptor = this.openFile(fd, RIGHT_FD_READ);
    const byteCount = this.readFile(descriptor.node, descriptor.position, this.buffers(vectorsPointer, vectorCount));
    descriptor.position += byteCount;
    this.setUint32(countPointer, byteCount);
  }

  fd_pread(fd, vectorsPointer, vectorCount, offset, countPointer) {
    const descriptor = this.openFile(fd, RIGHT_FD_READ);
    this.setUint32(countPointer, this.readFile(descriptor.node, positionOf(offset), this.buffers(vectorsPointer, vectorCount)));
  }

  fd_write(fd, vectorsPointer, vectorCount, countPointer) {
    const stream = this.descriptor(fd).stream;
    const views = this.buffers(vectorsPointer, vectorCount);
    if (stream !== undefined) {
      if (stream === 0) {
        return Errno.badFile;
      }
      let byteCount = 0;
      for (const view of views) {
        if (0 < view.byteLength) {
          this.output(stream, view.slice());
          byteCount += view.byteLength;
        }
      }
      this.setUint32(countPointer, byteCount);
      return Errno.success;
    }
    const descriptor = this.openFile(fd, RIGHT_FD_WRITE);
    if (descriptor.flags & FD_APPEND) {
      descriptor.position = descriptor.node.size;
    }
    const byteCount = this.writeFile(descriptor.node, descriptor.position, views);
    descriptor.position += byteCount;
    this.setUint32(countPointer, byteCount);
  }

  fd_pwrite(fd, vectorsPointer, vectorCount, offset, countPointer) {
    const descriptor = this.openFile(fd, RIGHT_FD_WRITE);
    this.setUint32(countPointer, this.writeFile(descriptor.node, positionOf(offset), this.buffers(vectorsPointer, vectorCount)));
  }

  fd_seek(fd, offset, whence, positionPointer) {
    if (this.descriptor(fd).node?.entries) {
      // Go rewinds a directory this way, and reads on by fd_readdir's own cookie
      if (offset === 0n && whence === 0) {
        this.setUint64(positionPointer, 0n);
        return Errno.success;
      }
      return Errno.isDirectory;
    }
    const descriptor = this.openFile(fd);
    const from = [0, descriptor.position, descriptor.node.size][whence];
    if (from === undefined) {
      return Errno.invalid;
    }
    descriptor.position = positionOf(BigInt(from) + offset);
    this.setUint64(positionPointer, BigInt(descriptor.position));
  }

  // The names of a directory, from the cookie on. The last one may be cut off where the buffer ends: the caller then
  // asks again from its cookie. The list is the one the directory had when it was read from its start.
  fd_readdir(fd, bufferPointer, bufferByteCount, cookie, usedPointer) {
    const descriptor = this.openDirectory(fd);
    if (cookie === 0n || !descriptor.listing) {
      descriptor.listing = [[".", descriptor.node], ["..", descriptor.node], ...descriptor.node.entries];
    }
    const buffer = this.range(bufferPointer, bufferByteCount);
    let used = 0;
    for (let index = Number(BigInt.asUintN(64, cookie)); index < descriptor.listing.length && used < buffer.byteLength; index += 1) {
      const [name, node] = descriptor.listing[index];
      const nameBytes = textEncoder.encode(name);
      const entry = new Uint8Array(24 + nameBytes.byteLength);
      const entryData = new DataView(entry.buffer);
      entryData.setBigUint64(0, BigInt(index + 1), true);
      entryData.setBigUint64(8, node.inode, true);
      entryData.setUint32(16, nameBytes.byteLength, true);
      entryData.setUint8(20, node.entries ? FILE_TYPE_DIRECTORY : FILE_TYPE_REGULAR);
      entry.set(nameBytes, 24);
      const part = entry.subarray(0, buffer.byteLength - used);
      buffer.set(part, used);
      used += part.byteLength;
    }
    this.setUint32(usedPointer, used);
  }

  path_open(fd, lookup, pathPointer, pathByteCount, openFlags, rights, inheritedRights, flags, fdPointer) {
    if (MAX_OPEN_FILE_COUNT <= this.descriptors.size) {
      return Errno.noSpace;
    }
    const place = this.locate(fd, pathPointer, pathByteCount);
    let node = place.node;
    if (!node) {
      if ((openFlags & OPEN_CREATE) === 0 || place.name === null) {
        return Errno.noEntry;
      }
      if (openFlags & OPEN_DIRECTORY) {
        return Errno.invalid;
      }
      node = this.files.newFile();
      this.files.add(place.directory, place.name, node);
    } else if ((openFlags & (OPEN_CREATE | OPEN_EXCLUSIVE)) === (OPEN_CREATE | OPEN_EXCLUSIVE)) {
      return Errno.exists;
    }
    if ((openFlags & OPEN_DIRECTORY) !== 0 && !node.entries) {
      return Errno.notDirectory;
    }
    const wanted = BigInt.asUintN(64, rights);
    if (node.entries && (wanted & RIGHT_FD_WRITE) !== 0n) {
      return Errno.isDirectory;
    }
    if ((openFlags & OPEN_TRUNCATE) !== 0 && !node.entries) {
      if ((wanted & RIGHT_FD_WRITE) === 0n) {
        return Errno.invalid;
      }
      this.files.resize(node, 0);
    }
    let opened = 4;
    while (this.descriptors.has(opened)) {
      opened += 1;
    }
    if (!node.entries) {
      node.openCount += 1;
    }
    this.descriptors.set(opened, { node, position: 0, flags, rights: wanted });
    this.setUint32(fdPointer, opened);
  }

  path_create_directory(fd, pathPointer, pathByteCount) {
    const place = this.locate(fd, pathPointer, pathByteCount);
    if (place.node) {
      return Errno.exists;
    }
    this.files.add(place.directory, place.name, this.files.newDirectory());
  }

  path_remove_directory(fd, pathPointer, pathByteCount) {
    const place = this.existing(fd, pathPointer, pathByteCount);
    if (!place.node.entries) {
      return Errno.notDirectory;
    }
    if (place.name === null) {
      return Errno.notPermitted;
    }
    if (0 < place.node.entries.size) {
      return Errno.notEmpty;
    }
    this.files.remove(place.directory, place.name);
  }

  path_unlink_file(fd, pathPointer, pathByteCount) {
    const place = this.existing(fd, pathPointer, pathByteCount);
    if (place.node.entries) {
      return Errno.isDirectory;
    }
    this.files.remove(place.directory, place.name);
  }

  path_rename(fd, pathPointer, pathByteCount, newFd, newPathPointer, newPathByteCount) {
    const from = this.existing(fd, pathPointer, pathByteCount);
    const to = this.locate(newFd, newPathPointer, newPathByteCount);
    if (from.name === null || to.name === null) {
      return Errno.notPermitted;
    }
    if (from.node === to.node) {
      return Errno.success;
    }
    if (from.node.entries && holdsDirectory(from.node, to.directory)) {
      return Errno.invalid;
    }
    if (to.node) {
      if (Boolean(from.node.entries) !== Boolean(to.node.entries)) {
        return to.node.entries ? Errno.isDirectory : Errno.notDirectory;
      }
      if (to.node.entries && 0 < to.node.entries.size) {
        return Errno.notEmpty;
      }
      this.files.remove(to.directory, to.name);
    }
    from.directory.entries.delete(from.name);
    from.directory.modified = currentTime();
    to.directory.entries.set(to.name, from.node);
    to.directory.modified = currentTime();
  }

  // Links aren't kept: every name is a file or a directory of its own.
  path_readlink(fd, pathPointer, pathByteCount) {
    this.existing(fd, pathPointer, pathByteCount);
    return Errno.invalid;
  }

  path_link() {
    return Errno.notSupported;
  }

  path_symlink() {
    return Errno.notSupported;
  }

  sock_accept() {
    return Errno.notSupported;
  }

  sock_shutdown() {
    return Errno.notSupported;
  }
}

// Everything of wasi_snapshot_preview1 that a file may import. Another name of it is a file for a newer host.
export const WASI_FUNCTION_NAMES = Object.getOwnPropertyNames(WasiHost.prototype).filter((name) => name.includes("_"));

function fileType(descriptor) {
  if (descriptor.stream !== undefined) {
    return FILE_TYPE_CHARACTER;
  }
  return descriptor.node.entries ? FILE_TYPE_DIRECTORY : FILE_TYPE_REGULAR;
}

function monotonicTime() {
  return BigInt(Math.round(performance.now() * 1000)) * 1000n;
}

function positionOf(offset) {
  if (offset < 0n || BigInt(Number.MAX_SAFE_INTEGER) < offset) {
    throw new WasiError(Errno.invalid);
  }
  return Number(offset);
}

// Whether `directory` is `parent` or lies somewhere below it.
function holdsDirectory(parent, directory) {
  if (parent === directory) {
    return true;
  }
  for (const node of parent.entries.values()) {
    if (node.entries && holdsDirectory(node, directory)) {
      return true;
    }
  }
  return false;
}
