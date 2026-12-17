/** Exact, source-reviewed diagnostic exclusions. Not a PASS waiver. */
const prefix='github.com/Fan6512/una-seller/backend/';
export const specialistCases=Object.freeze({
 s3:[
  ['internal/media','TestDisposableS3PrivateRoundTrip'],
  ['internal/httpapi','TestDisposableCopyImageHTTPUpload']
 ],
 restart:[
  ['internal/collections','TestPostgresProcessRestartPersistence'],
  ['internal/media','TestCopyImageWorkerPostgresRestart'],
  ['internal/meli','TestWB06CopyPostgresRestart'],
  ['internal/meli','TestListingWorkerLeaseRestartPostgres'],
  ['internal/meli','TestBillingSnapshotPostgresRestartPersistence'],
  ['internal/notifications','TestNotificationPostgresRestart']
 ],
 media:[
  ['internal/media','TestCopyImageEditorCommitted'],
  ['internal/media','TestCopyImageMigrationIdempotence'],
  ['internal/media','TestCopyImageWorkerIndependentClaims']
 ],
 d33:[
  'ReadCostSameFamily','DistinctFamilyOverhead','CheckpointSegmentCapacity','ReadCostMatrix','GateContentionMatrix','PostgresCheckpointToastStorage','PostgresCheckpointWALCost','RawSelectionMatrix','FamilyDistributionCrossover','MigrationPollCost'
 ].map(name=>['internal/meli','TestWB06D33Evidence'+name]),
 wh:[
  'Baseline','Burst','CommercialScope','Commercial','Contention','Readback','LateGeneration','Storage','Worker','Traffic','Phases'
 ].map(name=>['internal/notifications','TestNotificationPostgresPerformance'+name])
});
export function specialistFor(pkg,test){
 if(typeof pkg!=='string'||!pkg.startsWith(prefix))return null;
 for(const [mode,cases] of Object.entries(specialistCases))if(cases.some(([p,t])=>pkg===prefix+p&&t===test))return mode;
 return null;
}
// This is an observation only: strict gate remains false. A successful
// observation must have every other integrity/coverage/process check green.
// No fake PASS is inserted, and unknown/subtest skips are never waived.
export function observeCompatibility(report,verified,captureCode){
 if(captureCode!==0||report.issues.length||!Array.isArray(verified.errors))return {status:'FAIL',pending:[]};
 const skipped=report.packages.flatMap(p=>p.cases.filter(c=>c.status==='skip').map(c=>({package:p.package,test:c.test,specialist:specialistFor(p.package,c.test)})));
 if(verified.ok===true&&verified.errors.length===0&&skipped.length===0)return {status:'PASS',pending:[]};
 if(verified.ok!==false||!skipped.length||skipped.some(c=>!c.specialist)||verified.errors.length!==skipped.length)return {status:'FAIL',pending:[]};
 const key=x=>JSON.stringify([x.package,x.test]);
 const pending=new Set(skipped.map(key)),seen=new Set();
 for(const err of verified.errors){
  if(err.code!=='test-not-pass'||err.detail?.status!=='skip'||!pending.has(key(err.detail))||seen.has(key(err.detail)))return {status:'FAIL',pending:[]};
  seen.add(key(err.detail));
 }
 return {status:'SPECIALIST_PENDING',pending:skipped};
}
