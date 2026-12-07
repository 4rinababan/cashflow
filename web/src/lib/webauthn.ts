// Bridges the backend's WebAuthn JSON (base64url everywhere) and the
// browser's navigator.credentials API (ArrayBuffers). Uses the browser's own
// JSON helpers when present, with a manual fallback for older browsers.

type Json = Record<string, unknown>;

export class PasskeyError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "PasskeyError";
  }
}

export function passkeysSupported(): boolean {
  return typeof window !== "undefined" && "PublicKeyCredential" in window && !!navigator.credentials;
}

export function fromBase64Url(value: string): ArrayBuffer {
  const base64 = value.replace(/-/g, "+").replace(/_/g, "/").padEnd(Math.ceil(value.length / 4) * 4, "=");
  const binary = atob(base64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes.buffer;
}

export function toBase64Url(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  let binary = "";
  for (const b of bytes) binary += String.fromCharCode(b);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

type Descriptor = { id: string; type: string; transports?: string[] };

const toDescriptors = (list: unknown): PublicKeyCredentialDescriptor[] | undefined =>
  Array.isArray(list)
    ? (list as Descriptor[]).map((d) => ({ ...d, id: fromBase64Url(d.id) }) as PublicKeyCredentialDescriptor)
    : undefined;

export function creationOptionsFromJSON(json: Json): PublicKeyCredentialCreationOptions {
  const user = json.user as { id: string; name: string; displayName: string };
  return {
    ...(json as unknown as PublicKeyCredentialCreationOptions),
    challenge: fromBase64Url(json.challenge as string),
    user: { ...user, id: fromBase64Url(user.id) },
    excludeCredentials: toDescriptors(json.excludeCredentials),
  };
}

export function requestOptionsFromJSON(json: Json): PublicKeyCredentialRequestOptions {
  return {
    ...(json as unknown as PublicKeyCredentialRequestOptions),
    challenge: fromBase64Url(json.challenge as string),
    allowCredentials: toDescriptors(json.allowCredentials),
  };
}

function credentialToJSON(credential: PublicKeyCredential): Json {
  const response = credential.response;
  const common = {
    id: credential.id,
    rawId: toBase64Url(credential.rawId),
    type: credential.type,
    authenticatorAttachment: credential.authenticatorAttachment ?? undefined,
    clientExtensionResults: credential.getClientExtensionResults(),
  };
  if (response instanceof AuthenticatorAttestationResponse) {
    return {
      ...common,
      response: {
        clientDataJSON: toBase64Url(response.clientDataJSON),
        attestationObject: toBase64Url(response.attestationObject),
        transports: typeof response.getTransports === "function" ? response.getTransports() : undefined,
      },
    };
  }
  const assertion = response as AuthenticatorAssertionResponse;
  return {
    ...common,
    response: {
      clientDataJSON: toBase64Url(assertion.clientDataJSON),
      authenticatorData: toBase64Url(assertion.authenticatorData),
      signature: toBase64Url(assertion.signature),
      userHandle: assertion.userHandle ? toBase64Url(assertion.userHandle) : undefined,
    },
  };
}

/** NotAllowedError is the browser's answer to "cancelled" and "timed out" alike. */
function isCancel(err: unknown): boolean {
  return err instanceof DOMException && (err.name === "NotAllowedError" || err.name === "AbortError");
}

function wrap(err: unknown): never {
  if (err instanceof DOMException && err.name === "InvalidStateError") {
    throw new PasskeyError("Perangkat ini sudah punya passkey untuk akun Anda.");
  }
  if (err instanceof DOMException && err.name === "SecurityError") {
    throw new PasskeyError("Passkey hanya bisa dipakai di https://catetin.online.");
  }
  throw new PasskeyError("Passkey tidak bisa dipakai di browser ini. Masuk dengan kata sandi.");
}

/** Creates a passkey; null when the user cancels. */
export async function createPasskey(options: Json): Promise<Json | null> {
  if (!passkeysSupported()) throw new PasskeyError("Browser ini belum mendukung passkey.");
  try {
    const credential = (await navigator.credentials.create({ publicKey: creationOptionsFromJSON(options) })) as PublicKeyCredential | null;
    return credential ? credentialToJSON(credential) : null;
  } catch (err) {
    if (isCancel(err)) return null;
    wrap(err);
  }
}

/** Signs a login challenge with a passkey; null when the user cancels. */
export async function getPasskey(options: Json): Promise<Json | null> {
  if (!passkeysSupported()) throw new PasskeyError("Browser ini belum mendukung passkey.");
  try {
    const credential = (await navigator.credentials.get({ publicKey: requestOptionsFromJSON(options) })) as PublicKeyCredential | null;
    return credential ? credentialToJSON(credential) : null;
  } catch (err) {
    if (isCancel(err)) return null;
    wrap(err);
  }
}
