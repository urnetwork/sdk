// A small in-memory origin private file system for sidecar.wasm's island tests in Node: the subset cmd/sidecarwasm's
// store_opfs.go calls (directory and file handles by path, a file's move, sync access handles, a directory's entries,
// the quota's estimate), with the semantics those tests lean on. A handle names a path and not what stood there when
// it was made. A file with an open access handle can be neither moved, replaced nor removed, and has one such handle
// at a time. A move takes an existing file's place in one step. A write past the quota throws and writes nothing. The
// conformance tests are to pass in Chromium too (test/sidecarwasm_opfs_chromium.mjs), which keeps this fake honest.
//
// globalThis.fakeOpfs is the test's control: the quota, a cleared origin, another Worker's hold on a file, a call that the
// browser fails, a Worker that ends in the middle of its work, and what is stored, which snapshot() copies and restore()
// makes the origin's again. It is test code only.

class FakeDomException extends Error {
  constructor(name) {
    super(name);
    this.name = name;
  }
}

function newDirectory() {
  return {kind: "directory", entries: new Map()};
}

class FakeDisk {
  constructor() {
    this.quota = 1024 * 1024 * 1024;
    this.reset();
    this.stepsLeft = Infinity;
    this.stepNames = [];
    this.stopped = null;
    // which Worker runs, from 1
    this.life = 1;
    // whether the browser keeps the origin's storage under pressure, and whether it says so once it is asked to
    this.isPersisted = false;
    this.persistGranted = true;
    // each call made, by name, and the errors armed for the next of one
    this.calls = new Map();
    this.armed = new Map();
  }

  // Counts a call of name, and throws the error armed for it.
  called(name) {
    this.calls.set(name, (this.calls.get(name) ?? 0) + 1);
    const error = this.armed.get(name);
    if (error !== undefined) {
      this.armed.delete(name);
      throw new FakeDomException(error);
    }
  }

  reset() {
    this.root = newDirectory();
  }

  // Whether the Worker "ended", which the first call after its last step is told.
  ended(name) {
    if (0 < this.stepsLeft) return false;
    this.stopped?.(name);
    return true;
  }

  // One call of the browser's that changes something: refused forever once the Worker ended.
  step(name) {
    if (this.ended(name)) return false;
    this.stepsLeft -= 1;
    this.stepNames.push(name);
    return true;
  }

  find(path) {
    let node = this.root;
    for (const part of path) {
      if (node.kind !== "directory") return undefined;
      node = node.entries.get(part);
      if (node === undefined) return undefined;
    }
    return node;
  }

  directory(path) {
    const node = this.find(path);
    if (node === undefined) throw new FakeDomException("NotFoundError");
    if (node.kind !== "directory") throw new FakeDomException("TypeMismatchError");
    return node;
  }

  usage(node = this.root) {
    if (node.kind === "file") return node.bytes.length;
    let total = 0;
    for (const entry of node.entries.values()) total += this.usage(entry);
    return total;
  }
}

const disk = new FakeDisk();

// Answers the result of work, the browser's call of name, on a later task, as a browser does, or never once the Worker that
// asked ended, which its handles' life says: Go's goroutines of an ended Worker are still there in a test. changes names a
// step.
function answer(life, name, work, changes) {
  return new Promise((resolve, reject) => {
    setImmediate(() => {
      if (life !== disk.life) return;
      if (changes === undefined ? disk.ended("read") : !disk.step(changes)) return;
      try {
        disk.called(name);
        resolve(work());
      } catch (error) {
        reject(error);
      }
    });
  });
}

// Whether name is one a directory may hold; the browser throws a TypeError otherwise.
function checkName(name) {
  if (typeof name !== "string" || name === "" || name === "." || name === ".." || /[\/\\]/.test(name)) {
    throw new TypeError("a name that is not allowed");
  }
}

class FakeSyncAccessHandle {
  constructor(node) {
    this.node = node;
    this.open = true;
  }

  check() {
    if (!this.open || this.node.handle !== this) throw new FakeDomException("InvalidStateError");
  }

  read(view, {at = 0} = {}) {
    this.check();
    disk.called("read");
    const part = this.node.bytes.subarray(at, at + view.length);
    view.set(part);
    return part.length;
  }

  write(view, {at = 0} = {}) {
    this.check();
    disk.called("write");
    const end = at + view.length;
    const grows = Math.max(0, end - this.node.bytes.length);
    if (disk.quota < disk.usage() + grows) throw new FakeDomException("QuotaExceededError");
    // a Worker that ended wrote nothing more, and nobody hears of it
    if (!disk.step("write")) return view.length;
    if (0 < grows) {
      const grown = new Uint8Array(end);
      grown.set(this.node.bytes);
      this.node.bytes = grown;
    }
    this.node.bytes.set(view, at);
    return view.length;
  }

  truncate(byteCount) {
    this.check();
    disk.called("truncate");
    if (!disk.step("truncate")) return;
    const bytes = new Uint8Array(byteCount);
    bytes.set(this.node.bytes.subarray(0, byteCount));
    this.node.bytes = bytes;
  }

  getSize() {
    this.check();
    return this.node.bytes.length;
  }

  flush() {
    this.check();
    disk.called("flush");
    disk.step("flush");
  }

  close() {
    if (this.open && this.node.handle === this) this.node.handle = null;
    this.open = false;
  }
}

class FakeHandle {
  constructor(path, life) {
    this.path = path;
    this.life = life;
  }

  get name() {
    return this.path.at(-1) ?? "";
  }
}

class FakeFileHandle extends FakeHandle {
  get kind() {
    return "file";
  }

  node() {
    const node = disk.find(this.path);
    if (node === undefined) throw new FakeDomException("NotFoundError");
    if (node.kind !== "file") throw new FakeDomException("TypeMismatchError");
    return node;
  }

  // The file as it is now, as a File is a snapshot of the one it was taken from.
  getFile() {
    return answer(this.life, "getFile", () => {
      const node = this.node();
      if (node.unreadable) throw new FakeDomException("NotReadableError");
      return new File([node.bytes], this.name, {lastModified: node.writtenAt ?? 0});
    });
  }

  createSyncAccessHandle() {
    return answer(this.life, "createSyncAccessHandle", () => {
      const node = this.node();
      if (node.handle) throw new FakeDomException("NoModificationAllowedError");
      node.handle = new FakeSyncAccessHandle(node);
      return node.handle;
    });
  }

  // move(name), move(directory) or move(directory, name)
  move(first, second) {
    return answer(this.life, "move", () => {
      const [directory, name] = first instanceof FakeDirectoryHandle ?
        [first, second ?? this.name] : [{path: this.path.slice(0, -1)}, first];
      checkName(name);
      const node = this.node();
      const target = disk.directory(directory.path);
      const replaced = target.entries.get(name);
      if (node.handle || replaced?.handle) throw new FakeDomException("NoModificationAllowedError");
      if (replaced?.kind === "directory") throw new FakeDomException("InvalidModificationError");
      disk.directory(this.path.slice(0, -1)).entries.delete(this.name);
      target.entries.set(name, node);
      this.path = [...directory.path, name];
    }, "move");
  }
}

class FakeDirectoryHandle extends FakeHandle {
  get kind() {
    return "directory";
  }

  child(name, kind, create) {
    checkName(name);
    const entries = disk.directory(this.path).entries;
    let node = entries.get(name);
    if (node === undefined) {
      if (!create) throw new FakeDomException("NotFoundError");
      node = kind === "file" ? {kind, bytes: new Uint8Array(0), handle: null} : newDirectory();
      entries.set(name, node);
    }
    if (node.kind !== kind) throw new FakeDomException("TypeMismatchError");
    const path = [...this.path, name];
    return kind === "file" ? new FakeFileHandle(path, this.life) : new FakeDirectoryHandle(path, this.life);
  }

  getFileHandle(name, {create = false} = {}) {
    return answer(this.life, "getFileHandle", () => this.child(name, "file", create), create ? "create" : undefined);
  }

  getDirectoryHandle(name, {create = false} = {}) {
    return answer(this.life, "getDirectoryHandle", () => this.child(name, "directory", create), create ? "make" : undefined);
  }

  removeEntry(name, {recursive = false} = {}) {
    return answer(this.life, "removeEntry", () => {
      checkName(name);
      const entries = disk.directory(this.path).entries;
      const node = entries.get(name);
      if (node === undefined) throw new FakeDomException("NotFoundError");
      const open = (entry) => entry.kind === "file" ? Boolean(entry.handle) : [...entry.entries.values()].some(open);
      if (open(node)) throw new FakeDomException("NoModificationAllowedError");
      if (node.kind === "directory" && 0 < node.entries.size && !recursive) throw new FakeDomException("InvalidModificationError");
      entries.delete(name);
    }, "remove");
  }

  entries() {
    const {path, life} = this;
    let names = null;
    return {
      next: () => answer(life, "entries", () => {
        names ??= [...disk.directory(path).entries].map(([name, node]) => [name, {kind: node.kind}]);
        const pair = names.shift();
        return pair === undefined ? {done: true, value: undefined} : {done: false, value: pair};
      }),
    };
  }

  // Each entry's handle, by the names that stood at the first.
  async *values() {
    const names = this.entries();
    for (let next = await names.next(); !next.done; next = await names.next()) {
      const [name, {kind}] = next.value;
      const path = [...this.path, name];
      yield kind === "file" ? new FakeFileHandle(path, this.life) : new FakeDirectoryHandle(path, this.life);
    }
  }
}

// Every file handle of the disk ends, as the end of the Worker that holds them has it.
function endHandles(node) {
  if (node.kind === "file") node.handle = null;
  else node.entries.forEach(endHandles);
}

// Puts the fake on scope, Node's global or a test's, and answers its control.
export function installFakeOpfs(scope) {
  scope.FileSystemFileHandle = FakeFileHandle;
  Object.defineProperty(scope.navigator, "storage", {
    configurable: true,
    value: {
      getDirectory: () => answer(disk.life, "getDirectory", () => new FakeDirectoryHandle([], disk.life)),
      estimate: () => answer(disk.life, "estimate", () => ({quota: disk.quota, usage: disk.usage()})),
      persisted: () => answer(disk.life, "persisted", () => disk.isPersisted),
      persist: () => answer(disk.life, "persist", () => {
        disk.isPersisted = disk.persistGranted;
        return disk.isPersisted;
      }),
    },
  });
  const control = {
    // The origin's quota from now on.
    setQuota: (byteCount) => {
      disk.quota = byteCount;
    },
    get quota() {
      return disk.quota;
    },
    set quota(byteCount) {
      disk.quota = byteCount;
    },
    // Fails the browser's next call of name with an error of that name: failNext("move", "UnknownError").
    failNext: (name, error) => {
      disk.armed.set(name, error);
    },
    callCount: (name) => disk.calls.get(name) ?? 0,
    usage: () => disk.usage(),
    // The person clears the site's data. Handles still open end with their files.
    clear: () => {
      endHandles(disk.root);
      disk.reset();
    },
    // Another Worker opens the file, or lets it go.
    hold: (path) => {
      disk.find(path.split("/")).handle = {};
    },
    release: (path) => {
      disk.find(path.split("/")).handle = null;
    },
    // Lets go of every file, as the end of the Workers that hold them does.
    unlock: () => endHandles(disk.root),
    // When the file was written last, and whether the browser can read it.
    setFile: (path, writtenAt, unreadable) => {
      Object.assign(disk.find(path.split("/")), {writtenAt, unreadable});
    },
    // The Worker ends once it changed count more things: every later call never answers. The promise resolves at the
    // first such call, with its name.
    stopAfter: (count) => new Promise((resolve) => {
      disk.stepsLeft = count;
      disk.stepNames = [];
      disk.stopped = resolve;
    }),
    // The next Worker: the last one's file handles are gone, no call by what it had open is answered, and calls answer
    // again.
    restart: () => {
      endHandles(disk.root);
      disk.life += 1;
      disk.stepsLeft = Infinity;
      disk.stopped = null;
    },
    stepNames: () => disk.stepNames.join(","),
    // Every file under path, by its path from there, in order.
    files: (path) => {
      const found = [];
      const walk = (node, name) => {
        if (node.kind === "file") found.push(name);
        else for (const [entry, child] of node.entries) walk(child, name === "" ? entry : name + "/" + entry);
      };
      const top = disk.find(path === "" ? [] : path.split("/"));
      if (top !== undefined) walk(top, "");
      return found.sort();
    },
    // Every file's bytes by its path, and null by a path that ends in "/" for a directory that holds nothing.
    snapshot: () => {
      const files = {};
      const walk = (directory, path) => {
        if (directory.entries.size === 0 && path !== "") files[path] = null;
        for (const [name, node] of directory.entries) {
          if (node.kind === "directory") walk(node, path + name + "/");
          else files[path + name] = node.bytes.slice();
        }
      };
      walk(disk.root, "");
      return files;
    },
    // Makes the origin a snapshot's. Handles still open end with their files.
    restore: (files) => {
      endHandles(disk.root);
      disk.reset();
      for (const [path, bytes] of Object.entries(files)) {
        const parts = path.split("/");
        const name = parts.pop();
        let directory = disk.root;
        for (const part of parts) {
          if (!directory.entries.has(part)) directory.entries.set(part, newDirectory());
          directory = directory.entries.get(part);
        }
        if (name !== "") directory.entries.set(name, {kind: "file", bytes: new Uint8Array(bytes), handle: null});
      }
    },
  };
  scope.fakeOpfs = control;
  return control;
}
