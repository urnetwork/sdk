// The secret of a sign-in with a provider. The api takes a provider's identity
// token (`auth_jwt`: Google, Apple, Microsoft, X) once, and holds it to the
// random secret it first came with, so whoever reads the token on its way can't
// go on with it. Every request of this process that carries one token sends one
// secret. The secrets are in memory alone: never in a store, an error or a log.
// The Go sdk does the same (sign_in_secret.go).

/** How many sign-ins keep their secret; the oldest goes first. */
const SIGN_IN_SECRET_COUNT_LIMIT = 256;

// by the token without its signature, as the server knows it
const secrets = new Map<string, string>();

const secretFor = (authJwt: string): string => {
  const signedPart = authJwt.split(".").slice(0, 2).join(".");
  let secret = secrets.get(signedPart);
  if (secret === undefined) {
    const bytes = globalThis.crypto.getRandomValues(new Uint8Array(32));
    secret = Array.from(bytes, byte => byte.toString(16).padStart(2, "0")).join("");
    secrets.set(signedPart, secret);
    if (SIGN_IN_SECRET_COUNT_LIMIT < secrets.size) {
      secrets.delete(secrets.keys().next().value as string);
    }
  }
  return secret;
};

/**
 * The body to send: with the secret of the provider's token it carries, unless
 * the caller set one. Any other body is returned as it is.
 */
export const withSignInSecret = (body: unknown): unknown => {
  if (typeof body !== "object" || body === null) {
    return body;
  }
  const { auth_jwt: authJwt, sign_in_secret: given } = body as { auth_jwt?: unknown; sign_in_secret?: unknown };
  if (typeof authJwt !== "string" || authJwt === "" || given !== undefined) {
    return body;
  }
  return { ...body, sign_in_secret: secretFor(authJwt) };
};
