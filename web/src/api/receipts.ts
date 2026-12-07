import { request } from "./http";
import { receiptDraftSchema, type ReceiptDraft } from "./schemas";

export const receiptsApi = {
  /**
   * Sends one receipt photo for AI reading (POST /receipts/scan, multipart
   * field "image"). Returns a draft for the transaction form; the server
   * saves no transaction. workspaceId lets the photo be attached later.
   */
  scan(workspaceId: string, image: Blob): Promise<ReceiptDraft> {
    const form = new FormData();
    form.set("workspaceId", workspaceId);
    form.set("image", image, image.type === "image/jpeg" ? "struk.jpg" : "struk");
    return request("POST", "/receipts/scan", { body: form, schema: receiptDraftSchema });
  },
};
