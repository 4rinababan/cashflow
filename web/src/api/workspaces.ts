import { z } from "zod";
import { request, seg } from "./http";
import { inviteSchema, memberSchema, workspaceSchema, type Invite, type Member, type Workspace } from "./schemas";

export const workspacesApi = {
  list: (): Promise<Workspace[]> => request("GET", "/workspaces", { schema: z.array(workspaceSchema) }),
  create: (name: string): Promise<Workspace> => request("POST", "/workspaces", { body: { name }, schema: workspaceSchema }),
  rename: (id: string, name: string): Promise<Workspace> =>
    request("PATCH", `/workspaces/${seg(id)}`, { body: { name }, schema: workspaceSchema }),
  members: (id: string): Promise<Member[]> => request("GET", `/workspaces/${seg(id)}/members`, { schema: z.array(memberSchema) }),
  removeMember: (id: string, userId: string): Promise<void> => request("DELETE", `/workspaces/${seg(id)}/members/${seg(userId)}`),
  invite: (id: string, phone: string): Promise<Invite> =>
    request("POST", `/workspaces/${seg(id)}/invites`, { body: { phone }, schema: inviteSchema }),
  myInvites: async (): Promise<Invite[]> =>
    (await request("GET", "/workspaces/invites", { schema: z.object({ invites: z.array(inviteSchema).nullable() }) })).invites ?? [],
  acceptInvite: (inviteId: string): Promise<Workspace> =>
    request("POST", `/workspaces/invites/${seg(inviteId)}/accept`, { schema: workspaceSchema }),
};
