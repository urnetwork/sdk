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
    // the controller of a screen by its name in the sdk, "" for one that the page's Worker has
    controllerOf(name) {
      const controller = name.replace(/^Sidecar/, "");
      const found = controller[0].toLowerCase() + controller.slice(1);
      return controllers[found] ? found : "";
    },
    async open(controller, args) {
      await host();
      const id = await page.evaluate(([controller, args]) => {
        const opened = window.accountHost.openSidecarViewController(controller, args);
        if (!opened) return 0;
        if (controller === "teamPlan") {
          // areas/team/useTeamPlan.js
          opened.act("setBuild", {distribution: "web", beta: false});
          opened.act("setGuest", {guest: "no"});
        }
        opened.start();
        window.accountView = (window.accountView ?? 1 << 20) + 1;
        window.accountViews.set(window.accountView, opened);
        return window.accountView;
      }, [controller, named(controllers[controller].params, args, controller)]);
      if (!id) throw new Error("the site's sdk opens no " + controller);
      return id;
    },
    read: (view) => page.evaluate((view) => window.accountViews.get(view).getSnapshot(), view),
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
