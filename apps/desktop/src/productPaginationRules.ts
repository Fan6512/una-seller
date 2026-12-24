export function validProductTotal(value: unknown): number | null {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0 ? value : null;
}
export function lastProductPageOffset(total: number, size: number) {
  return Math.min(Math.floor(100000 / size) * size, Math.max(0, Math.ceil(total / size) - 1) * size);
}

type ListingCountTask = {
  id:string;state:"queued"|"running"|"retry_wait"|"needs_review"|"completed"|"failed";
  processed:number;saved:number;
};
export function listingTaskRefreshDecision(previous:ListingCountTask|null,next:ListingCountTask) {
  const transitioned=previous?.id!==next.id||previous.state!==next.state;
  const changed=transitioned||previous?.processed!==next.processed||previous.saved!==next.saved;
  const count=transitioned&&(next.state==="completed"||next.state==="failed"||next.state==="needs_review");
  // The initial list request already reads the scope. An initial active
  // status must not cancel its count; later committed progress updates rows.
  return {changed,count,refresh:changed&&(previous!==null||count)};
}
