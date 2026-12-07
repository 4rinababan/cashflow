import { z } from "zod";
import { request, setSession, seg } from "./http";
import { authResultSchema, challengeSchema, passkeySchema, type AuthResult, type Passkey } from "./schemas";
import { createPasskey, getPasskey } from "../lib/webauthn";

export const passkeysApi = {
  list: async (): Promise<Passkey[]> => (await request("GET", "/auth/passkeys", { schema: z.object({ passkeys: z.array(passkeySchema) }) })).passkeys,
  remove: (id: string): Promise<void> => request("DELETE", `/auth/passkeys/${seg(id)}`),

  /** Adds a passkey on this device. False when the user cancels. */
  async add(name: string): Promise<boolean> {
    const challenge = await request("POST", "/auth/passkeys/register/begin", { schema: challengeSchema });
    const credential = await createPasskey(challenge.publicKey);
    if (!credential) return false;
    await request("POST", "/auth/passkeys/register/finish", { body: { ceremonyId: challenge.ceremonyId, name, credential } });
    return true;
  },

  /** Signs in with a passkey. Null when the user cancels. */
  async signIn(): Promise<AuthResult | null> {
    const challenge = await request("POST", "/auth/passkeys/login/begin", { schema: challengeSchema, auth: false });
    const credential = await getPasskey(challenge.publicKey);
    if (!credential) return null;
    const result = await request("POST", "/auth/passkeys/login/finish", {
      body: { ceremonyId: challenge.ceremonyId, credential },
      schema: authResultSchema,
      auth: false,
    });
    setSession(result);
    return result;
  },
};
