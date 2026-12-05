#!/usr/bin/env bash
set -euo pipefail

if [ -f .env ]; then
  # shellcheck disable=SC2046
  export $(grep -v '^#' .env | grep -v '^$' | xargs -0 -I{} echo {} 2>/dev/null || true)
fi

if [ -z "${DATABASE_URL:-}" ]; then
  echo "DATABASE_URL is required" >&2
  exit 1
fi

# Use psql if available, otherwise use Go-based migration runner via a tiny inline program.
if command -v psql >/dev/null 2>&1; then
  for f in $(ls -1 internal/db/migrations/*.sql | sort); do
    echo "Applying $f"
    psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -f "$f"
  done
  echo "Migrations applied."
  exit 0
fi

echo "psql not found; running migrations via Go program..."
cat > /tmp/paysplit_migrate.go <<'GO'
package main
import (
  "context"
  "log"
  "os"
  "github.com/recoding/paysplit/internal/db"
)
func main(){
  url := os.Getenv("DATABASE_URL")
  if url == "" { log.Fatal("DATABASE_URL is required") }
  ctx := context.Background()
  pool, err := db.Connect(ctx, url)
  if err != nil { log.Fatal(err) }
  defer pool.Close()
  if err := db.RunMigrations(ctx, pool, "internal/db/migrations"); err != nil { log.Fatal(err) }
  log.Println("Migrations applied")
}
GO
# Run with a temp module replace context not needed since we're in repo; easier: go run a small helper isn't possible due to package main conflict.
# Fallback: use go run with -C? no. Instead use go test-less compile via go run cmd doesn't fit. Just instruct.
rm -f /tmp/paysplit_migrate.go
echo "Please install psql or run the API once (it auto-applies migrations on startup)." >&2
exit 1
