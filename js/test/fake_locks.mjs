// The Web Locks of one browser for sidecar.wasm's tests in Node, as cmd/sidecarwasm asks for them: exclusive ones that are
// taken now or not at all. It is test code only.

export function installFakeLocks(scope) {
  const held = new Set();
  Object.defineProperty(scope.navigator, "locks", {
    configurable: true,
    value: {
      async request(name, {ifAvailable} = {}, callback) {
        if (ifAvailable !== true) throw new Error("the fake has nobody wait for a lock");
        await null;
        if (held.has(name)) return callback(null);
        held.add(name);
        try {
          return await callback({name, mode: "exclusive"});
        } finally {
          held.delete(name);
        }
      },
      query: async () => ({held: [...held].map((name) => ({name, mode: "exclusive"})), pending: []}),
    },
  });
}
