// What earlier sign-ins left in this browser, as ur.io asks for it where nobody is signed in, and has it erased (DESIGN.md, decision
// 1471): ur.io/react/src/app/sidecar/areas/setup/LeftData.jsx and connection/leftData.js. The question is the key origin's own sheet,
// which alone names the networks, and its button alone erases.

// A network's row: the only one is plain text, and of more each has a box.
const rows = "#kept-text ~ p:has(bdi), #kept-text ~ label.kept-row";

export const left = ({page, keyOrigin, signIn, request, overPage, pressIn, ask, signedOut}) => {
  // The site's client in a frame that takes no sign-in, for as long as does needs it.
  const asNobody = async (does) => {
    if (await signIn()) throw new Error("somebody is signed in, and the page doesn't ask");
    await page.evaluate((keyOrigin) => {
      window.member = new window.MemberSidecarClient({document, window, keyOrigin});
      return window.member.mount();
    }, keyOrigin);
    try {
      return await does();
    } finally {
      await page.evaluate(() => { window.member.close(); window.member = undefined; });
    }
  };
  // a row says a network's name, and the beginning of its id behind it
  const nameIn = async (row) => (await row.innerText()).trim().split(" · ")[0];
  const rowsOf = async (dialog) => {
    await dialog.locator(rows).first().waitFor();
    return dialog.locator(rows).all();
  };
  const press = (dialog, name, ended) => pressIn(dialog.getByRole("button", {name, exact: true}), ended);

  return {
    // shell/SignOut.jsx with "Remove this browser from my devices" off: all of the network stays in this browser
    sign_out_alone: async () => {
      await signedOut();
      return true;
    },
    // The networks that the question names. Its Cancel leaves them all.
    left_data: () => asNobody(async () => {
      const names = [];
      if (!(await request("kept_look")).kept.some) return names;
      await overPage("eraseKept", {}, async (dialog, ended) => {
        for (const row of await rowsOf(dialog)) names.push(await nameIn(row));
        await press(dialog, "Cancel", ended);
      });
      return names;
    }),
    // The person's yes to it, with the box off at every network but those chosen, or their no.
    erase_left_data: ({args: [chosen]}) => asNobody(() => overPage("eraseKept", {}, async (dialog, ended) => {
      for (const row of await rowsOf(dialog)) {
        if (!chosen.includes(await nameIn(row))) await row.getByRole("checkbox").uncheck();
      }
      const yes = await ask("presence", await dialog.getByRole("heading").first().innerText(), await dialog.innerText());
      await press(dialog, yes ? "Erase from this device" : "Cancel", ended);
    })),
  };
};
