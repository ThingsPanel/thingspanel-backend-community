"""Build the standalone publisher against Encore's immutable catalog store."""

import argparse
from pathlib import Path
import shutil
import subprocess
import tempfile


out = Path(__file__).resolve().parent
root = out.parents[1] / "encore-api"
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("-o", "--output", type=Path, default=out / "sync-linux")
args = parser.parse_args()

store = root / "l3-core/connectorcatalog/provider_catalog_store.go"
source = store.read_text(encoding="utf-8")
source = source.replace("package connectorcatalog", "package main", 1)
source = source.replace(
    '"encore.dev/storage/sqldb"',
    '"github.com/jackc/pgx/v5"\n"github.com/jackc/pgx/v5/pgxpool"',
)
start = source.index("var providerCatalogDB =")
end = source.index("\n\nvar (", start)
source = source[:start] + """var providerCatalogDB *pgxpool.Pool
type catalogTx struct { pgx.Tx }
func (t *catalogTx) Commit() error { return t.Tx.Commit(context.Background()) }
func (t *catalogTx) Rollback() error { return t.Tx.Rollback(context.Background()) }
""" + source[end:]
source = source.replace(
    "tx, err := providerCatalogDB.Begin(ctx)",
    "nativeTx, err := providerCatalogDB.Begin(ctx)\n tx := &catalogTx{nativeTx}",
).replace("*sqldb.Tx", "*catalogTx").replace("sqldb.ErrNoRows", "pgx.ErrNoRows")

with tempfile.TemporaryDirectory(prefix="catalogpublish", dir=root) as temp:
    work = Path(temp)
    (work / "store.go").write_bytes(source.encode("utf-8"))
    shutil.copyfile(out / "publisher.go.template", work / "main.go")
    # Schema identity hashes exact bytes. Normalize checkout line endings only
    # for the embedded manifests so Windows and Linux builds agree.
    for manifest in ("gateway", "subdevice", "standalone", "rtu-gateway", "rtu-subdevice", "http-standalone"):
        name = manifest + ".json"
        body = (out / "manifests" / name).read_bytes()
        (work / name).write_bytes(body.replace(b"\r\n", b"\n"))
    subprocess.run(
        ["go", "build", "-p", "2", "-trimpath", "-o", str(args.output.resolve()), "."],
        cwd=work,
        check=True,
    )
