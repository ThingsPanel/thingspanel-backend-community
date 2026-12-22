from pathlib import Path
import tempfile,subprocess,shutil
root=Path(__file__).resolve().parents[2]/'encore-api'
out=Path(__file__).resolve().parent
work=Path(tempfile.mkdtemp(prefix='catalogpublish',dir=root))
try:
 s=(root/'l3-core/connectorcatalog/provider_catalog_store.go').read_text().replace('package connectorcatalog','package main',1).replace('"encore.dev/storage/sqldb"','"github.com/jackc/pgx/v5"\n"github.com/jackc/pgx/v5/pgxpool"')
 start=s.index('var providerCatalogDB ='); end=s.index('\n\nvar (',start)
 s=s[:start]+'''var providerCatalogDB *pgxpool.Pool
 type catalogTx struct { pgx.Tx }
 func (t *catalogTx) Commit() error { return t.Tx.Commit(context.Background()) }
 func (t *catalogTx) Rollback() error { return t.Tx.Rollback(context.Background()) }
'''+s[end:]
 s=s.replace('tx, err := providerCatalogDB.Begin(ctx)','nativeTx, err := providerCatalogDB.Begin(ctx)\n tx := &catalogTx{nativeTx}').replace('*sqldb.Tx','*catalogTx').replace('sqldb.ErrNoRows','pgx.ErrNoRows')
 (work/'store.go').write_text(s)
 shutil.copy(out/'publisher.go.template',work/'main.go')
 subprocess.run(['go','build','-o',str(out/'sync-linux'),'.'],cwd=work,check=True)
finally: shutil.rmtree(work)
