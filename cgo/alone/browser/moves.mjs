// The page of a storage's move as its person uses it (ur.io/react/src/app/sidecar/areas/storage/Move.jsx). Only sidecar-whole.wasm
// moves a browser's storage: the first yes has the page load that program and start anew with it, as connection.js does, and the page
// of the move is gone. The person opens it again, looks for the same and says yes to what it lists then, so a journey's one yes
// is both. The browser signs a move with its passkey, which the person has made before.

const waitMillis = 100000;

export const moves = ({page, request, startAnew, isReady, addKey, screens}) => {
  // each open page of a move by the Worker's name for it: the journey's number of it, and what the person looked for
  const looks = new Map();
  const press = async (view, action, args = {}) => (await request("view_act", {view, controller: "storageMove", action, args})).value ?? null;
  const until = async (what, done) => {
    for (const end = Date.now() + waitMillis; Date.now() < end; await page.waitForTimeout(100)) {
      const found = await done();
      if (found) return found;
    }
    throw new Error("the page of the move: " + what);
  };
  // nothing while its program ends
  const shown = (view) => request("view_read", {view}).then((reply) => reply.view.snapshot, () => null);
  const isAsked = () => page.evaluate(() => window.askedAnew);
  const offered = (view) => until("nothing is offered", async () => {
    const snapshot = await shown(view);
    return snapshot && !snapshot.act_id && (snapshot.move?.blocked_id || snapshot.move?.can_start) && snapshot.move;
  });
  // Whether the page starts anew after the person's yes. Else the storage moves, or the page says why not.
  const isAnew = async (view) => {
    const start = Date.now();
    let hasActed = false;
    return "anew" === await until("the yes comes to nothing", async () => {
      if (await isAsked()) return "anew";
      const snapshot = await shown(view);
      if (!snapshot) return "";
      if (!snapshot.act_id) return (hasActed || start + 10000 < Date.now()) && "here";
      hasActed = true;
      return ["moving", "done"].includes(snapshot.move?.step_id) && "here";
    });
  };
  // Opens the page of the move again after the new start, at the same look.
  const again = async (view) => {
    const {number, look} = looks.get(view);
    await startAnew();
    await until("the browser isn't there again", isReady);
    const opened = (await request("view_open", {controller: "storageMove", args: {}})).view.id;
    looks.clear();
    open(opened, number, look);
    screens[number - 1] = opened;
    if (look) await press(opened, look);
    return opened;
  };
  const open = (view, number, look = "") => looks.set(view, {number, look});
  return {
    open,
    act: async (view, action, args) => {
      if (action === "startMove" || action === "resume") {
        await addKey();
        const value = await press(view, action, args);
        if (!await isAnew(view)) return value;
        const opened = await again(view);
        const {plan_version: version, can_start: canStart} = await offered(opened);
        // the journey sees why it can't move
        if (!canStart) return null;
        await press(opened, "startMove", {plan_version: version, place_key: ""});
        if (await isAnew(opened)) throw new Error("the page starts anew at the second yes too");
        return null;
      }
      const value = await press(view, action, args);
      if (!action.startsWith("lookFor")) return value;
      looks.get(view).look = action;
      if (action !== "lookForDevice") return value;
      // the first program lists no devices: it offers the other one, and that lists them
      const {blocked_id: blocked, places} = await until("no device is looked for", async () => {
        const move = (await shown(view))?.move;
        return (move?.blocked_id || move?.places?.length) && move;
      });
      if (blocked !== "program" || places?.length) return value;
      await addKey();
      await press(view, "startMove", {plan_version: (await offered(view)).plan_version, place_key: ""});
      if (!await isAnew(view)) throw new Error("the page doesn't load the program that moves a storage");
      await again(view);
      return null;
    },
  };
};
