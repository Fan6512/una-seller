// Copy task status is server evidence, never inferred from elapsed time.
export type CopyTaskSelection = {
  request_id: string;
  store_id: string;
  site_id: string;
  logistic_type: string;
  item_id: string;
};

export type CopyTaskStatus = {
  id: string;
  state: "queued" | "running" | "retry_wait" | "needs_review" | "completed" | "cancelled" | "failed";
  product_id: string | null;
  error_code?: string;
  publication_blocked: boolean;
  image_count: number;
  pending_images: number;
  ready_images: number;
  failed_images: number;
  unresolved_images: number;
  review_count: number;
  missing_image_groups?: number | null; // current gallery/SKU groups with no main slot
  updated_at: string;
  finished_at?: string | null;
};

// The caller creates the UUID once per deliberate copy and retains the exact
// payload for uncertain responses. No target store or official IDs are added.
export function copyTaskPayload(selection: CopyTaskSelection): CopyTaskSelection {
  return {
    request_id: selection.request_id,
    store_id: selection.store_id,
    site_id: selection.site_id,
    logistic_type: selection.logistic_type,
    item_id: selection.item_id,
  };
}

export function copyTaskPath(id?: string, cancel = false): string {
  const base = "/api/v1/stores/copy-tasks";
  if (id === undefined) {
    if (cancel) throw new Error("Cancellation requires a task ID");
    return base;
  }
  if (!id.trim()) throw new Error("Missing copy task ID");
  return base + "/" + encodeURIComponent(id) + (cancel ? "/cancel" : "");
}

export function copyTaskActive(state: CopyTaskStatus["state"]): boolean {
  return state === "queued" || state === "running" || state === "retry_wait";
}

// completed means atomic product insertion only. Current image counts can
// change after edits; source review count is historical. Do not infer local
// readiness or permission to publish from task status or a full image count.
export function copyTaskObservation(task: CopyTaskStatus) {
  const counts = [task.image_count, task.pending_images, task.ready_images,
    task.failed_images, task.unresolved_images];
  const countsKnown = counts.every(n => Number.isSafeInteger(n) && n >= 0)
    && task.image_count === task.pending_images + task.ready_images
      + task.failed_images + task.unresolved_images;
  const productId = task.state === "completed" && typeof task.product_id === "string"
    && task.product_id.trim() ? task.product_id : null;
  return {
    active: copyTaskActive(task.state),
    productId,
    imageCounts: productId && countsKnown ? {
      total: task.image_count, pending: task.pending_images, ready: task.ready_images,
      failed: task.failed_images, unresolved: task.unresolved_images,
    } : null,
  };
}

// A full slot partition is not proof of image completeness without the
// current expected gallery/SKU groups. Older servers may omit this field.
export function copyImageNeedsAttention(task:CopyTaskStatus):boolean {
  if(task.state!=="completed"||!task.product_id||task.pending_images>0)return false;
  const counts=copyTaskObservation(task).imageCounts;
  return !counts||counts.total===0||counts.failed>0||counts.unresolved>0||
    task.missing_image_groups!==0;
}
export function copyAttentionKey(task:CopyTaskStatus):string|null {
  if(task.state==="needs_review"||task.state==="failed"||task.state==="completed"&&!task.product_id)
    return JSON.stringify(["copy",task.state,task.error_code??"",task.product_id]);
  if(copyImageNeedsAttention(task))return JSON.stringify(["images",task.image_count,task.ready_images,
    task.failed_images,task.unresolved_images,task.missing_image_groups??null]);
  return null;
}
