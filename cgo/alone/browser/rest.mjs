// What ur.io's own code does around the screens of feedback and the account's end, as ../app/rest.go has it for the other
// apps: ur.io/react/src/app/feedback/feedbackRequest.js, app/screens/AppSettings.jsx and app/sidecar/areas/setup/DeletedNetwork.jsx.

const needs = ["private", "safe", "global", "collaborate", "app_control", "block_data_brokers", "block_ads", "focus", "connect_servers",
  "run_servers", "prevent_cyber", "audit", "zero_trust", "visualize"];

// How long the Worker may take to hear of the deletion and to erase.
const eraseMillis = 120_000;

export const rest = ({page, api, signIn, open, request}) => ({
  send_feedback: async ({args: [form]}) => {
    if (form.logs) throw new Error("ur.io's feedback form takes no logs");
    const sent = await api("/feedback/send-feedback", {needs: {...Object.fromEntries(needs.map((name) => [name, false])), other: form.text},
      star_count: form.stars}, await signIn());
    return {id: sent.feedback_id, logs: ""};
  },
  is_taken: async ({args: [form]}) => {
    try {
      const {network, verification_required: verification} = await api("/auth/login-with-password",
        {user_auth: form.address, password: form.password, verify_otp_numeric: true});
      return !!(network || verification);
    } catch (error) {
      // a refusal has words, a failure of the way there only a number
      if (error instanceof TypeError || /: \d+$/.test(error.message)) throw error;
      return false;
    }
  },
  delete_account: async () => {
    await api("/auth/network-delete", {}, await signIn());
    // the page restarts its Worker, which hears from the server that the network is gone
    await open();
    const {view} = await request("view_open", {controller: "deletedNetwork", args: {kind_id: "account", network_name: ""}});
    let asked = "";
    for (const end = Date.now() + eraseMillis; ;) {
      const {snapshot} = (await request("view_read", {view})).view;
      if (snapshot?.state_id === "erased") break;
      if (snapshot?.state_id === "offer" && snapshot.can_erase && asked !== snapshot.key) {
        asked = snapshot.key;
        await request("view_act", {view, controller: "deletedNetwork", action: "erase", args: {key: asked}});
      }
      if (end < Date.now()) throw new Error("the erase ended with " + JSON.stringify(snapshot));
      await page.waitForTimeout(200);
    }
    await page.evaluate(() => localStorage.removeItem("by_jwt"));
    await open();
    return {ok: true};
  },
});
