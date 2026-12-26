// The key origin's own sheets over ur.io's page, which the page can neither press nor read, and the person's passkey, which is asked
// for in them alone (mmm: sidecar.ur.io/v1/loader.js, guardedSheets; decisions 1437 and 1441). Whatever is confirmed here is
// confirmed by a press on the sheet's own button, and a no is its Cancel.

import {existsSync, readFileSync, writeFileSync} from "node:fs";

// How long the person goes on pressing one sheet.
const pressMillis = 60_000;
// The name that ur.io's passkeys are bound to (loader.js, presenceRpId), which the devtools leave out where they list them.
const passkeyName = "ur.io";

// ask shows the person what a sheet says, and waits for their yes or no. passkeys is the file that keeps this computer's passkeys
// through a restart.
export async function keyOriginSheets({context, page, keyOrigin, ask, passkeys}) {
  // A window's authenticator is its own in the devtools, and a computer's passkeys are every window's.
  const authenticatorOf = async (window) => {
    const devtools = await context.newCDPSession(window);
    await devtools.send("WebAuthn.enable");
    const {authenticatorId} = await devtools.send("WebAuthn.addVirtualAuthenticator", {options: {protocol: "ctap2", transport: "internal",
      hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true}});
    const held = async () => (await devtools.send("WebAuthn.getCredentials", {authenticatorId})).credentials;
    const take = async (credentials) => {
      const has = new Set((await held()).map(({credentialId}) => credentialId));
      for (const credential of credentials) {
        if (!has.has(credential.credentialId)) await devtools.send("WebAuthn.addCredential", {authenticatorId, credential: {rpId: passkeyName, ...credential}});
      }
    };
    return {devtools, held, take};
  };
  const own = await authenticatorOf(page);
  if (existsSync(passkeys)) await own.take(JSON.parse(readFileSync(passkeys, "utf8")));
  const keepPasskeys = async () => writeFileSync(passkeys, JSON.stringify(await own.held()), {mode: 0o600});
  own.devtools.on("WebAuthn.credentialAdded", keepPasskeys);
  own.devtools.on("WebAuthn.credentialAsserted", keepPasskeys);

  const frame = async () => {
    const is = (frame) => frame.url().startsWith(keyOrigin + "/v1/");
    for (let i = 0; i < 100 && !page.frames().some(is); i += 1) await page.waitForTimeout(100);
    return page.frames().find(is);
  };

  // Presses the button until its sheet is over: in the first second nothing that is pressed counts, nor before the sheet's end was
  // seen. It presses in the one sheet that the person answered, never in the next that stands in its place.
  const pressIn = async (button, ended) => {
    let over = false;
    ended.then(() => { over = true; }, () => { over = true; });
    const answered = await button.evaluateHandle((drawn) => drawn.closest("dialog"));
    for (const end = Date.now() + pressMillis; !over;) {
      const drawn = (await button.elementHandles().catch(() => []))[0];
      if (!drawn || !await drawn.evaluate((drawn, dialog) => dialog !== null && drawn.closest("dialog") === dialog, answered).catch(() => false)) return;
      if (Date.now() > end) throw new Error("the sheet takes no press: " + await answered.evaluate((dialog) => dialog.innerText).catch(() => ""));
      await answered.evaluate((dialog) => dialog.querySelector(".end")?.scrollIntoView()).catch(() => {});
      await drawn.click({timeout: 1500}).catch(() => {});
      await page.waitForTimeout(500);
    }
  };
  const cancelOf = (dialog) => dialog.getByRole("button", {name: "Cancel", exact: true});
  // A sheet that only confirms: its one button beside Cancel, whose name is what the person agrees to.
  const confirmOf = (dialog) => dialog.getByRole("button").filter({hasNotText: /^Cancel$/}).first();

  // One of the key origin's own sheets over the page, laid by the client's call named method, and what the person does there.
  // It ends with the outcome alone.
  const overPage = async (method, asks, does) => {
    await page.evaluate(([method, asks]) => { window.sheet = window.member[method]({...asks, language: "en", theme: "dark"}); }, [method, asks]);
    const ended = page.evaluate(() => window.sheet).then((reply) => {
      if (!reply?.ok) throw new Error(method + ": " + reply?.code);
      return reply.sheet.outcome;
    });
    const dialog = (await frame()).getByRole("dialog");
    // a sheet that isn't there says why at once
    await Promise.race([dialog.waitFor(), ended]);
    await Promise.race([does(dialog, ended), ended]);
    return ended;
  };

  // What the person sees in the sheet, and their yes or no to it.
  const confirmIn = async (dialog, ended) => {
    await confirmOf(dialog).waitFor();
    const yes = await ask("presence", await dialog.getByRole("heading").first().innerText(), await dialog.innerText());
    await pressIn(yes ? confirmOf(dialog) : cancelOf(dialog), ended);
  };

  // An act of the page, or a decision, that needs the person's word has the frame lay a sheet by itself. Each is asked about on its
  // own. The frame tells nothing while it is hidden, so the page's client says when one is gone.
  const isLaid = (sheet) => page.evaluate((sheet) => window.member?.laid?.sheet === sheet, sheet);
  let following = Promise.resolve();
  await page.exposeFunction("sheetIsLaid", (sheet) => {
    following = following.then(async () => {
      if (!await isLaid(sheet)) return;
      const gone = page.waitForFunction((sheet) => window.member?.laid?.sheet !== sheet, sheet, {timeout: 0});
      gone.catch(() => {});
      const dialog = (await frame()).getByRole("dialog");
      await dialog.waitFor({timeout: 10_000});
      await confirmIn(dialog, gone);
      await gone;
    }).catch((error) => { console.error("a sheet that asks:", error.message); });
  });

  return {
    frame, overPage, pressIn,
    // In the page, once its client is there: tells of each sheet that the frame laid, and of none that the page asked for.
    follow: () => page.evaluate(() => {
      window.sheetsSeen ??= new MutationObserver(() => {
        const laid = window.member?.laid?.sheet;
        if (laid && laid !== window.sheetSeen) window.sheetIsLaid(laid);
        window.sheetSeen = laid;
      });
      window.sheetsSeen.observe(document.documentElement, {subtree: true, attributes: true, attributeFilter: ["hidden"]});
    }),
    // connection/pageApprovals.js, addKey: this browser's passkey, made in a window of the key origin's own and used once there.
    // What became of it: added, or closed where the person left.
    addKey: async () => {
      const made = new Map();
      const outcome = await overPage("showSheet", {sheet: "passkey"}, async (dialog, ended) => {
        const opened = context.waitForEvent("page", {timeout: pressMillis});
        opened.catch(() => {});
        await pressIn(dialog.getByRole("button", {name: "Open the window", exact: true}), Promise.race([ended, opened]));
        const window = await opened;
        const there = await authenticatorOf(window);
        await there.take(await own.held());
        for (const event of ["credentialAdded", "credentialAsserted"]) {
          there.devtools.on("WebAuthn." + event, ({credential}) => made.set(credential.credentialId, credential));
        }
        const inside = window.getByRole("dialog");
        await inside.waitFor();
        await confirmIn(inside, ended);
      });
      // what was made there is this computer's from now on, also where the person left before it was used
      await own.take(made.values());
      await keepPasskeys();
      return outcome;
    },
    keepPasskeys,
  };
}
