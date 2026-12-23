// A fake origin private file system for Node, beside fake_indexeddb.mjs: the calls the page Worker's island uses
// (cmd/sidecarwasm/storage_opfs_js.go; sidecar DESIGN §18.8's Islands, D-SDK-36), with the rules of the browser's that
// the island's files depend on. Each call answers by a promise, as the browser's does, but a sync access handle's own.
//
//   names    getFileHandle and getDirectoryHandle answer NotFoundError for none and TypeMismatchError for the other
//            kind; removeEntry refuses a directory that holds names with InvalidModificationError
//   locks    a file has one FileSystemSyncAccessHandle in the whole origin. While it is open a second, a move of the
//            file or over it, and its removal are NoModificationAllowedError
//   move     puts a file in its new name's place at once, and refuses a directory that stands there
//   room     quota and usage as navigator.storage.estimate() tells them; a write past the quota is QuotaExceededError
//   clear    takes every file, as an eviction of the origin's bucket does: a handle made before it finds nothing
//
// installFakeOpfs(target) puts navigator.storage and FileSystemFileHandle on target, Node's global or a test's, and the
// control as target.fakeOpfs. The tree is the control's, so an island outlives a Worker the way the browser's does:
// snapshot() is its files by path, and restore() makes one of them.

const domError = (name) => new DOMException("fake OPFS: " + name, name);

class FakeFile {
  constructor() {
    this.bytes = new Uint8Array(0);
    this.locked = false;
  }
}

class FakeDirectory {
  constructor() {
    this.entries = new Map();
  }
}

// The bytes the files below directory hold.
function usage(directory) {
  let count = 0;
  for (const entry of directory.entries.values()) {
    count += entry instanceof FakeDirectory ? usage(entry) : entry.bytes.byteLength;
  }
  return count;
}

export class FakeOpfs {
  constructor(options = {}) {
    this.quota = options.quota ?? 1024 * 1024 * 1024;
    this.persistGranted = options.persisted ?? true;
    this.isPersisted = false;
    this.root = new FakeDirectory();
    // each call made, by name, and the errors armed for the next of one: failNext("move", "UnknownError")
    this.calls = new Map();
    this.armed = new Map();
  }

  // Fails the next call of name with a DOMException of that error.
  failNext(name, error) {
    this.armed.set(name, error);
  }

  callCount(name) {
    return this.calls.get(name) ?? 0;
  }

  // Counts a call of name, and throws the error armed for it.
  called(name) {
    this.calls.set(name, this.callCount(name) + 1);
    const error = this.armed.get(name);
    if (error !== undefined) {
      this.armed.delete(name);
      throw domError(error);
    }
  }

  // Takes the origin's files, as an eviction does: every handle made before finds nothing.
  clear() {
    const drop = (directory) => {
      for (const entry of directory.entries.values()) {
        if (entry instanceof FakeDirectory) drop(entry);
      }
      directory.entries.clear();
    };
    drop(this.root);
  }

  // Lets go of every lock, as the end of the Worker that holds them does.
  unlock() {
    const visit = (directory) => {
      for (const entry of directory.entries.values()) {
        if (entry instanceof FakeDirectory) visit(entry);
        else entry.locked = false;
      }
    };
    visit(this.root);
  }

  // Every file by its path, "/" at a directory's end for one that holds nothing.
  snapshot() {
    const files = {};
    const visit = (directory, path) => {
      if (directory.entries.size === 0 && path !== "") files[path] = null;
      for (const [name, entry] of directory.entries) {
        if (entry instanceof FakeDirectory) visit(entry, path + name + "/");
        else files[path + name] = entry.bytes.slice();
      }
    };
    visit(this.root, "");
    return files;
  }

  // Makes the tree a snapshot's.
  restore(files) {
    this.root = new FakeDirectory();
    for (const [path, bytes] of Object.entries(files)) {
      const parts = path.split("/");
      const name = parts.pop();
      let directory = this.root;
      for (const part of parts) {
        if (!directory.entries.has(part)) directory.entries.set(part, new FakeDirectory());
        directory = directory.entries.get(part);
      }
      if (name !== "") {
        const file = new FakeFile();
        file.bytes = new Uint8Array(bytes);
        directory.entries.set(name, file);
      }
    }
  }
}

// Whether name is one a directory may hold; the browser throws a TypeError otherwise.
function checkName(name) {
  if (typeof name !== "string" || name === "" || name === "." || name === ".." || /[/\\]/.test(name)) {
    throw new TypeError("Name is not allowed.");
  }
}

class FakeSyncAccessHandle {
  constructor(opfs, file) {
    this.opfs = opfs;
    this.file = file;
    this.open = true;
  }

  check() {
    if (!this.open) throw domError("InvalidStateError");
  }

  read(buffer, options = {}) {
    this.check();
    this.opfs.called("read");
    const at = options.at ?? 0;
    const part = this.file.bytes.subarray(Math.min(at, this.file.bytes.byteLength), at + buffer.byteLength);
    buffer.set(part);
    return part.byteLength;
  }

  write(buffer, options = {}) {
    this.check();
    this.opfs.called("write");
    const at = options.at ?? 0;
    const end = at + buffer.byteLength;
    const grown = Math.max(0, end - this.file.bytes.byteLength);
    if (this.opfs.quota < usage(this.opfs.root) + grown) {
      throw domError("QuotaExceededError");
    }
    if (grown !== 0) {
      const bytes = new Uint8Array(end);
      bytes.set(this.file.bytes);
      this.file.bytes = bytes;
    }
    this.file.bytes.set(buffer, at);
    return buffer.byteLength;
  }

  truncate(size) {
    this.check();
    const bytes = new Uint8Array(size);
    bytes.set(this.file.bytes.subarray(0, size));
    this.file.bytes = bytes;
  }

  getSize() {
    this.check();
    return this.file.bytes.byteLength;
  }

  flush() {
    this.check();
    this.opfs.called("flush");
  }

  close() {
    if (this.open) {
      this.open = false;
      this.file.locked = false;
    }
  }
}

// A handle names an entry by its directory and name, as the browser's does, and finds what stands there at each call.
class FakeFileHandle {
  constructor(opfs, directory, name) {
    Object.assign(this, {kind: "file", opfs, directory, name});
  }

  file() {
    const file = this.directory.entries.get(this.name);
    if (!(file instanceof FakeFile)) throw domError("NotFoundError");
    return file;
  }

  async getFile() {
    this.opfs.called("getFile");
    return new File([this.file().bytes.slice()], this.name);
  }

  async createSyncAccessHandle() {
    this.opfs.called("createSyncAccessHandle");
    const file = this.file();
    if (file.locked) throw domError("NoModificationAllowedError");
    file.locked = true;
    return new FakeSyncAccessHandle(this.opfs, file);
  }

  // move(name), move(directory) or move(directory, name)
  async move(first, second) {
    this.opfs.called("move");
    const directory = first instanceof FakeDirectoryHandle ? first.directory : this.directory;
    const name = first instanceof FakeDirectoryHandle ? second ?? this.name : first;
    checkName(name);
    const file = this.file();
    const replaced = directory.entries.get(name);
    if (file.locked || replaced?.locked) throw domError("NoModificationAllowedError");
    if (replaced instanceof FakeDirectory) throw domError("InvalidModificationError");
    this.directory.entries.delete(this.name);
    directory.entries.set(name, file);
    Object.assign(this, {directory, name});
  }
}

class FakeDirectoryHandle {
  constructor(opfs, directory, name) {
    Object.assign(this, {kind: "directory", opfs, directory, name});
  }

  // The entry at name of the wanted kind, made where create asks.
  entry(name, Kind, create) {
    checkName(name);
    let entry = this.directory.entries.get(name);
    if (entry === undefined && create) {
      entry = new Kind();
      this.directory.entries.set(name, entry);
    }
    if (entry === undefined) throw domError("NotFoundError");
    if (!(entry instanceof Kind)) throw domError("TypeMismatchError");
    return entry;
  }

  async getFileHandle(name, options = {}) {
    this.opfs.called("getFileHandle");
    this.entry(name, FakeFile, options.create === true);
    return new FakeFileHandle(this.opfs, this.directory, name);
  }

  async getDirectoryHandle(name, options = {}) {
    this.opfs.called("getDirectoryHandle");
    return new FakeDirectoryHandle(this.opfs, this.entry(name, FakeDirectory, options.create === true), name);
  }

  async removeEntry(name, options = {}) {
    this.opfs.called("removeEntry");
    checkName(name);
    const entry = this.directory.entries.get(name);
    if (entry === undefined) throw domError("NotFoundError");
    const locked = (at) => at instanceof FakeDirectory ? [...at.entries.values()].some(locked) : at.locked;
    if (entry instanceof FakeDirectory && entry.entries.size !== 0 && options.recursive !== true) {
      throw domError("InvalidModificationError");
    }
    if (locked(entry)) throw domError("NoModificationAllowedError");
    this.directory.entries.delete(name);
  }

  async *values() {
    this.opfs.called("values");
    for (const name of [...this.directory.entries.keys()]) {
      const entry = this.directory.entries.get(name);
      if (entry instanceof FakeDirectory) yield new FakeDirectoryHandle(this.opfs, entry, name);
      else if (entry !== undefined) yield new FakeFileHandle(this.opfs, this.directory, name);
    }
  }
}

// Puts the fake on target and answers its control. opfs is one made before, whose files stand.
export function installFakeOpfs(target, opfs = new FakeOpfs()) {
  const storage = {
    getDirectory: async () => {
      opfs.called("getDirectory");
      return new FakeDirectoryHandle(opfs, opfs.root, "");
    },
    estimate: async () => ({quota: opfs.quota, usage: usage(opfs.root)}),
    persisted: async () => opfs.isPersisted,
    persist: async () => {
      opfs.isPersisted = opfs.persistGranted;
      return opfs.isPersisted;
    },
  };
  // Node's own navigator is a getter, so its storage is put on what it answers
  if (target.navigator === undefined) target.navigator = {};
  Object.defineProperty(target.navigator, "storage", {value: storage, configurable: true});
  Object.defineProperty(target, "FileSystemFileHandle", {value: FakeFileHandle, configurable: true, writable: true});
  target.fakeOpfs = opfs;
  return opfs;
}
