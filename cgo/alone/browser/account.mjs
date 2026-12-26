// ur.io's screens that need no device: their controllers run in the site's own sdk.wasm over the person's sign-in, not in the
// Worker of the key origin (ur.io/react: device/accountHost.js and sidecar/connection/accountController.js).

import {existsSync, readFileSync} from "node:fs";

// parts.account is {views, sdk, exec}: the sdk's js/account_views.gen.json, sdk.wasm, and Go's wasm_exec.js.
export async function accountPages({context, page, parts, config, pageOrigin, signIn, named}) {
  if (!parts.account || !existsSync(parts.account.sdk)) return {};
  const controllers = JSON.parse(readFileSync(parts.account.views, "utf8"));
  for (const [path, from, contentType] of [["/sdk.wasm", parts.account.sdk, "application/wasm"], ["/wasm_exec.js", parts.account.exec, "text/javascript"]]) {
    await context.route(pageOrigin + path, (route) => route.fulfill({body: readFileSync(from), contentType}));
  }

  // one host for a sign-in, and the sign-in after it takes its place
  const host = async () => page.evaluate(async ([apiUrl, platformUrl, byJwt]) => {
    if (!window.URnetworkNewAccountHost) {
      window.accountSdk ??= (async () => {
        await import("/wasm_exec.js");
        const go = new window.Go();
        const {instance} = await WebAssembly.instantiateStreaming(fetch("/sdk.wasm"), go.importObject);
        go.run(instance);
        // device/pageLog.js: what the program writes from now on, for the feedback form alone
        const {writeSync} = globalThis.fs, decoder = new TextDecoder();
        window.accountLog = "";
        globalThis.fs.writeSync = function (fd, bytes, ...rest) {
          window.accountLog += decoder.decode(bytes);
          return writeSync.call(this, fd, bytes, ...rest);
        };
      })();
      await window.accountSdk;
    }
    if (window.accountJwt === byJwt) return;
    window.accountHost?.close();
    window.accountHost = window.URnetworkNewAccountHost(apiUrl, platformUrl, byJwt);
    window.accountHost.setClientInfo("web", "0.0.0", "web");
    window.accountJwt = byJwt;
    window.accountViews = new Map();
  }, [config.api_url, config.platform_url, await signIn()]);

  return {
    // sidecar/shell/shellStore.js: the site shows Sidecar while the server has it open for the account, by its word for this
    // sign-in. ask is a sign-in, and the tab that comes back
    async shellIsOpen(ask) {
      await host();
      return page.evaluate((ask) => {
        if (window.accountShellOf !== window.accountHost) {
          window.accountShell?.close();
          window.accountShell = window.accountHost.openSidecarShellViewController({
            get: () => localStorage.getItem("sidecar_shell") ?? "", set: (line) => localStorage.setItem("sidecar_shell", line)});
          window.accountShell.start();
          window.accountShellOf = window.accountHost;
          ask = true;
        }
        if (ask) window.accountShell.refreshAvailability();
        return window.accountShell.getSnapshot().open;
      }, ask);
    },
    // what shows with the shell alone follows it: the compute balance under the transfer balance
    shellIs: (on, views) => page.evaluate(([on, views]) => {
      for (const view of views) window.accountViews?.get(view)?.act("setOn", {on});
    }, [on, [...views].filter(([, controller]) => controllers[controller].actions?.setOn).map(([view]) => view)]),
    // Account > Beta, and the explainer behind Burner and Bot: beta/BetaCard.jsx
    async beta(act) {
      await host();
      const call = {ask: "earlyAccessRequest", leave: "earlyAccessLeave"}[act];
      if (!call) throw new Error("the card has no " + act);
      const {error} = await page.evaluate((call) => window.accountHost[call]("sidecar"), call);
      if (error) throw new Error(`${act}: ${error.code}`);
      return true;
    },
    // Account > Settings > Rate URnetwork: screens/Support.jsx, device/useViewControllers.js. The log goes as the page shows it
    async sendFeedback(form) {
      await host();
      const answered = page.waitForResponse((response) => response.url().endsWith("/feedback/send-feedback") && response.request().method() === "POST");
      answered.catch(() => {});
      const sent = await page.evaluate(async ({text, stars, logs}) => {
        const form = window.accountHost.openFeedbackViewController();
        form.start();
        try {
          let state = "";
          if (logs) {
            if (!form.setLog) throw new Error("ur.io's feedback form takes no logs");
            form.addLogListener((now) => { state = now; });
            let shown = "";
            for (const end = Date.now() + 30_000; !shown;) {
              // a page that has only just started has written nothing yet
              if (Date.now() > end) throw new Error("the page has no log to show");
              shown = form.setLog(window.accountLog);
              if (!shown) await new Promise((next) => setTimeout(next, 500));
            }
          }
          const failed = await new Promise((end) => {
            form.addFeedbackSendErrorListener((kind) => end(kind || "failed"));
            form.addFeedbackSendSuccessListener(() => end(""));
            form.sendFeedback(text, stars);
          });
          if (failed) throw new Error("the feedback isn't sent: " + failed);
          for (const end = Date.now() + 60_000; logs && (!state || state === "uploading") && Date.now() < end;) await new Promise((next) => setTimeout(next, 200));
          return {logs: state};
        } finally {
          form.close?.();
        }
      }, form);
      return {id: (await (await answered).json()).feedback_id, ...sent};
    },
    // the controller of a screen by its name in the sdk, "" for one that the page's Worker has
    controllerOf(name) {
      const controller = name.replace(/^Sidecar/, "");
      const found = controller[0].toLowerCase() + controller.slice(1);
      return controllers[found] ? found : "";
    },
    async open(controller, args) {
      await host();
      const id = await page.evaluate(([controller, args, follows]) => {
        const opened = window.accountHost.openSidecarViewController(controller, args);
        if (!opened) return 0;
        if (controller === "teamPlan") {
          // areas/team/useTeamPlan.js
          opened.act("setBuild", {distribution: "web", beta: false});
          opened.act("setGuest", {guest: "no"});
        }
        if (controller === "computePlans") {
          // areas/compute/usePlans.js: what a payment was left with is kept in the browser, for this person alone
          opened.act("setBuild", {distribution: "web", beta: false});
          const person = JSON.parse(atob(window.accountJwt.split(".")[1].replaceAll("-", "+").replaceAll("_", "/"))).network_id;
          const kept = JSON.parse(localStorage.getItem("ur_compute_plans") ?? "null");
          if (kept?.person === person) opened.act("restoreState", {text: kept.text});
          opened.act("setGuest", {guest: "no"});
          window.accountKeepsPlans = (view, snapshot) => {
            if (window.accountViews.get(view) !== opened) return;
            const {ok, value: text} = opened.act("savedState");
            if (ok && snapshot.keeps_payment) localStorage.setItem("ur_compute_plans", JSON.stringify({person, text}));
            else if (ok) localStorage.removeItem("ur_compute_plans");
          };
        }
        // areas/compute/Compute.jsx
        if (controller === "compute") opened.act("setBuild", {distribution: "web", beta: false});
        if (follows) opened.act("setOn", {on: !!window.accountShell?.getSnapshot().open});
        opened.start();
        window.accountView = (window.accountView ?? 1 << 20) + 1;
        window.accountViews.set(window.accountView, opened);
        return window.accountView;
      }, [controller, named(controllers[controller].params, args, controller), !!controllers[controller].actions?.setOn]);
      if (!id) throw new Error("the site's sdk opens no " + controller);
      return id;
    },
    read: (view) => page.evaluate((view) => {
      const snapshot = window.accountViews.get(view).getSnapshot();
      window.accountKeepsPlans?.(view, snapshot);
      return snapshot;
    }, view),
    async act(view, controller, action, args) {
      const {params} = controllers[controller].actions[action] ?? {};
      if (!params) throw new Error(`${controller} has no ${action} in ur.io's sdk`);
      const {ok, code, value} = await page.evaluate(([view, action, given]) => window.accountViews.get(view).act(action, given),
        [view, action, named(params, args, action)]);
      if (!ok) throw new Error(`${controller}.${action}: ${code}`);
      return value ?? null;
    },
    close: (view) => page.evaluate((view) => {
      window.accountViews.get(view)?.close();
      window.accountViews.delete(view);
    }, view),
  };
}
