import { test } from "node:test";
import assert from "node:assert/strict";
import { typeErrors } from "./type-errors.ts";

test("Go and OpenAPI auth-code arguments accept the same nullable request identity", () => {
  const source = `
    import type { AuthCodeLoginArgs as GoArgs } from "../src/generated/types.js";
    import type { AuthCodeLoginArgs as WireArgs } from "../src/generated/openapi.js";
    const nullable: GoArgs = { auth_code: "code", request_id: null };
    const wire: WireArgs = nullable;
    const reverse: GoArgs = wire;
  `;
  assert.deepEqual(typeErrors(source, "NodeNext"), []);
});
