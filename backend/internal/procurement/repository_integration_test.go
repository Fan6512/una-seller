package procurement

import (
 "context"
 "errors"
 "fmt"
 "os"
 "testing"
 "time"

 "github.com/jackc/pgx/v5/pgxpool"
 "github.com/Fan6512/una-seller/backend/migrations"
)

func TestPUR01B1APostgresFourTableContract(t *testing.T) {
 dsn:=os.Getenv("TEST_DATABASE_URL")
 if dsn=="" { if os.Getenv("CI")!="" { t.Fatal("TEST_DATABASE_URL missing in CI") }; t.Skip("requires disposable PostgreSQL 17") }
 cfg,err:=pgxpool.ParseConfig(dsn);if err!=nil{t.Fatal(err)}
 if len(cfg.ConnConfig.Database)<5||cfg.ConnConfig.Database[len(cfg.ConnConfig.Database)-5:]!="_test"{t.Fatal("requires disposable _test database")}
 ctx,cancel:=context.WithTimeout(context.Background(),90*time.Second);defer cancel()
 db,err:=pgxpool.NewWithConfig(ctx,cfg);if err!=nil{t.Fatal(err)};defer db.Close()
 if err=migrations.Apply(ctx,db);err!=nil{t.Fatal(err)}
 if err=migrations.Apply(ctx,db);err!=nil{t.Fatalf("idempotent migration: %v",err)}
 repo,err:=NewRepository(db);if err!=nil{t.Fatal(err)}
 var owner,other,storeID string
 if err=db.QueryRow(ctx,"INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&owner);err!=nil{t.Fatal(err)}
 if err=db.QueryRow(ctx,"INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&other);err!=nil{t.Fatal(err)}
 seller:=fmt.Sprintf("9%d",time.Now().UnixNano())
 child:=seller+"1"
 marketplaces:=fmt.Sprintf("[{\"user_id\":%q,\"site_id\":\"MLM\",\"logistic_type\":\"remote\"}]",child)
 if err=db.QueryRow(ctx,`INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status)
 VALUES($1::uuid,$2,'connected',$3,$3,clock_timestamp()+interval '1 hour',$4::jsonb,'verified') RETURNING id::text`,owner,seller,[]byte("synthetic-token"),marketplaces).Scan(&storeID);err!=nil{t.Fatal(err)}
 account,err:=repo.CreatePendingAccount(ctx,owner,"Synthetic HXY","https://jiahong.huoxiaoyi.com/api/open/developer_platform");if err!=nil{t.Fatal(err)}
 active,err:=repo.ActivateAccount(ctx,owner,account.ID,1,"tenant-test",seller,make([]byte,32),"test-key-v1");if err!=nil{t.Fatal(err)}
 if active.Status!="active"||active.AuthRevision!=2{t.Fatalf("activation not persisted: %+v",active)}
 if _,err=repo.GetAccount(ctx,other,account.ID);!errors.Is(err,ErrNotFound){t.Fatalf("cross-owner read: %v",err)}
 second,err:=repo.CreatePendingAccount(ctx,other,"Other HXY","https://jiahong.huoxiaoyi.com/api/open/developer_platform");if err!=nil{t.Fatal(err)}
 if _,err=repo.ActivateAccount(ctx,other,second.ID,1,"tenant-test",seller,make([]byte,32),"test-key-v1");err==nil{t.Fatal("same external identity was registered by another owner")}
 if err=repo.UpsertWarehouses(ctx,owner,account.ID,active.AuthRevision,[]Warehouse{{ID:"0007",Name:ptr("Main")}});err!=nil{t.Fatal(err)}
 mapping:=MappingInput{AccountID:account.ID,StoreID:storeID,ParentSellerID:seller,SiteID:"MLM",LogisticType:"remote",ChildSellerID:child,ItemID:"MLM123",VariantKey:"variation:98765",GoodsID:"goods-1",GoodsSKUID:"sku-1",SpecSummary:"Black",UnitCostCNY:ptr("12.50"),EvidenceVerified:true}
 mappingID,err:=repo.ConfirmMapping(ctx,owner,owner,mapping);if err!=nil{t.Fatal(err)}
 if mappingID==""{t.Fatal("mapping id missing")}
 wrong:=mapping;wrong.ChildSellerID="not-authorized";if _,err=repo.ConfirmMapping(ctx,owner,owner,wrong);!errors.Is(err,ErrConflict){t.Fatalf("unauthorized child mapping accepted: %v",err)}
 if _,err=repo.ConfirmMapping(ctx,owner,owner,mapping);!errors.Is(err,ErrConflict){t.Fatalf("duplicate mapping without CAS accepted: %v",err)}
 mapping.ExpectedRevision=1;mapping.GoodsSKUID="sku-2"
 if _,err=repo.ConfirmMapping(ctx,owner,owner,mapping);err!=nil{t.Fatalf("CAS mapping replacement: %v",err)}
 lease1,err:=repo.AcquireSyncLease(ctx,owner,account.ID,20*time.Second);if err!=nil{t.Fatal(err)}
 if _,err=repo.AcquireSyncLease(ctx,owner,account.ID,20*time.Second);!errors.Is(err,ErrConflict){t.Fatalf("parallel lease accepted: %v",err)}
 if _,err=db.Exec(ctx,"UPDATE app.procurement_accounts SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1::uuid",account.ID);err!=nil{t.Fatal(err)}
 lease2,err:=repo.AcquireSyncLease(ctx,owner,account.ID,20*time.Second);if err!=nil{t.Fatal(err)}
 if lease2.Epoch<=lease1.Epoch{t.Fatalf("epoch did not advance: old=%d new=%d",lease1.Epoch,lease2.Epoch)}
 row:=StockRow{GoodsSKUID:"sku-1",GoodsID:"goods-1",Available:i64(0),Locked:i64(3),OnWay:i64(5)}
 if err=repo.PublishWarehouseSnapshot(ctx,owner,account.ID,"0007",lease1,1,[]StockRow{row},true);!errors.Is(err,ErrConflict){t.Fatalf("stale lease published: %v",err)}
 if err=repo.PublishWarehouseSnapshot(ctx,owner,account.ID,"0007",lease2,1,[]StockRow{row},true);err!=nil{t.Fatal(err)}
 got,err:=repo.ListStock(ctx,owner,account.ID,"sku-1",5*time.Minute);if err!=nil||len(got)!=1||!got[0].UsableNow||got[0].Available==nil||*got[0].Available!=0{t.Fatalf("explicit zero not preserved: %#v %v",got,err)}
 bad:=StockRow{GoodsSKUID:"sku-bad",GoodsID:"goods-1",Available:i64(-1)}
 if err=repo.PublishWarehouseSnapshot(ctx,owner,account.ID,"0007",lease2,1,[]StockRow{bad},true);!errors.Is(err,ErrInvalid){t.Fatalf("negative stock accepted: %v",err)}
 if err=repo.PublishWarehouseSnapshot(ctx,owner,account.ID,"0007",lease2,1,nil,false);err!=nil{t.Fatal(err)}
 got,err=repo.ListStock(ctx,owner,account.ID,"sku-1",5*time.Minute);if err!=nil||len(got)!=1||got[0].UsableNow||got[0].Available==nil||*got[0].Available!=0{t.Fatalf("partial read erased history or remained usable: %#v %v",got,err)}
 if err=repo.DisconnectAccount(ctx,owner,account.ID);err!=nil{t.Fatal(err)}
 if _,err=repo.AcquireSyncLease(ctx,owner,account.ID,20*time.Second);!errors.Is(err,ErrConflict){t.Fatalf("disconnected account acquired lease: %v",err)}
 var rls bool
 if err=db.QueryRow(ctx,`SELECT relrowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='app' AND c.relname='warehouse_stock_cache'`).Scan(&rls);err!=nil||!rls{t.Fatalf("RLS not enabled: %v %v",rls,err)}
 // The test is disposable and cleans only its own synthetic rows.
 _,_=db.Exec(ctx,"DELETE FROM app.warehouse_stock_cache WHERE account_id=$1::uuid",account.ID)
 _,_=db.Exec(ctx,"DELETE FROM app.warehouse_sku_mapping WHERE account_id=$1::uuid",account.ID)
 _,_=db.Exec(ctx,"DELETE FROM app.procurement_warehouses WHERE account_id=$1::uuid",account.ID)
 _,_=db.Exec(ctx,"DELETE FROM app.procurement_accounts WHERE id IN ($1::uuid,$2::uuid)",account.ID,second.ID)
 _,_=db.Exec(ctx,"DELETE FROM app.meli_store_connections WHERE id=$1::uuid",storeID)
 _,_=db.Exec(ctx,"DELETE FROM app.users WHERE id IN ($1::uuid,$2::uuid)",owner,other)
}

func ptr(s string)*string{return &s}
func i64(v int64)*int64{return &v}
