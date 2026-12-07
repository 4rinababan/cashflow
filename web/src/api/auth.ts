import { request, requestWithStatus, setSession } from "./http";
import {
  authResultSchema,
  resetStartedSchema,
  signupStartedSchema,
  userSchema,
  type AuthResult,
  type ResetStarted,
  type SignupStarted,
  type User,
} from "./schemas";

export interface SignupInput {
  phone: string;
  displayName: string;
  email: string;
  password: string;
}

export const authApi = {
  async login(identifier: string, password: string): Promise<AuthResult> {
    const result = await request("POST", "/auth/login", { body: { identifier, password }, schema: authResultSchema, auth: false });
    setSession(result);
    return result;
  },

  startSignup(input: SignupInput): Promise<SignupStarted> {
    return request("POST", "/auth/signup/start", { body: input, schema: signupStartedSchema, auth: false });
  },

  /** Null while the WhatsApp message has not arrived (202); throws ApiError 410 when expired. */
  async completeSignup(signup: SignupStarted): Promise<AuthResult | null> {
    const { data } = await requestWithStatus("POST", "/auth/signup/complete", authResultSchema, {
      signupId: signup.signupId,
      secret: signup.secret,
    });
    if (data) setSession(data);
    return data;
  },

  /** Same answer whether or not the number has an account. */
  startPasswordReset(phone: string, newPassword: string): Promise<ResetStarted> {
    return request("POST", "/auth/password-reset/start", { body: { phone, newPassword }, schema: resetStartedSchema, auth: false });
  },

  /** Null while the WhatsApp message has not arrived (202); throws ApiError 410 when expired. */
  async completePasswordReset(reset: ResetStarted): Promise<AuthResult | null> {
    const { data } = await requestWithStatus("POST", "/auth/password-reset/complete", authResultSchema, {
      resetId: reset.resetId,
      secret: reset.secret,
    });
    if (data) setSession(data);
    return data;
  },

  /** Ends every other session; this one continues with the returned tokens. 403: wrong current password. */
  async changePassword(currentPassword: string, newPassword: string): Promise<AuthResult> {
    const result = await request("POST", "/auth/password", { body: { currentPassword, newPassword }, schema: authResultSchema });
    setSession(result);
    return result;
  },

  me(): Promise<User> {
    return request("GET", "/auth/me", { schema: userSchema });
  },

  async logout(): Promise<void> {
    try {
      await request("POST", "/auth/logout", { body: {} });
    } finally {
      setSession(null);
    }
  },

  async deleteAccount(): Promise<void> {
    await request("DELETE", "/auth/me");
    setSession(null);
  },
};

