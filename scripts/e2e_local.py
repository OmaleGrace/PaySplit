#!/usr/bin/env python3
"""
Local end-to-end check (no real provider calls, no real money).

Starts a fake Paystack server, boots the compiled API against a throwaway PostgreSQL database and
drives: register -> admin pay-in -> signed webhook -> automatic split -> ledger reconciliation,
plus idempotency/duplicate-webhook/authorization checks.

Requires: python3, psql, a PostgreSQL server, and the API binary (make build).
  E2E_DB_URL   default postgres://ps:ps@localhost:5432/paysplit_e2e?sslmode=disable
  API_BIN      default ./bin/paysplit
"""
import hashlib, hmac, json, os, subprocess, sys, threading, time, urllib.request, urllib.error
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

DB = os.environ.get("E2E_DB_URL", "postgres://ps:ps@localhost:5432/paysplit_e2e?sslmode=disable")
BIN = os.environ.get("API_BIN", "./bin/paysplit")
API_PORT, FAKE_PORT = 8097, 8096
SECRET = "sk_test_e2e_secret"
BASE = f"http://localhost:{API_PORT}/api/v1"
state = {"init": {}, "transfers": {}}

class Fake(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def _send(self, data, code=200):
        b = json.dumps({"status": True, "message": "ok", "data": data}).encode()
        self.send_response(code); self.send_header("content-type", "application/json"); self.end_headers(); self.wfile.write(b)
    def _body(self):
        n = int(self.headers.get("content-length") or 0); return json.loads(self.rfile.read(n) or b"{}")
    def do_POST(self):
        b = self._body()
        if self.path == "/transaction/initialize":
            state["init"][b["reference"]] = b
            return self._send({"authorization_url": "https://checkout.paystack.test/" + b["reference"], "access_code": "ac", "reference": b["reference"]})
        if self.path == "/transferrecipient": return self._send({"recipient_code": "RCP_" + b["account_number"]})
        if self.path == "/transfer":
            state["transfers"][b["reference"]] = state["transfers"].get(b["reference"], 0) + 1
            return self._send({"transfer_code": "TRF_" + b["reference"], "reference": b["reference"], "status": "success", "amount": b["amount"], "currency": "NGN"})
        self._send({}, 404)
    def do_GET(self):
        if self.path.startswith("/transaction/verify/"):
            ref = self.path.rsplit("/", 1)[1]; i = state["init"].get(ref)
            if not i: return self._send({"status": "abandoned"}, 404)
            return self._send({"status": "success", "reference": ref, "amount": i["amount"], "currency": "NGN", "channel": "card",
                               "customer": {"email": i["email"]}, "metadata": i.get("metadata", {})})
        if self.path.startswith("/transfer/verify/"):
            ref = self.path.rsplit("/", 1)[1]
            return self._send({"transfer_code": "TRF_" + ref, "reference": ref, "status": "success"})
        self._send({}, 404)

def psql(sql, db=DB):
    r = subprocess.run(["psql", db, "-At", "-v", "ON_ERROR_STOP=1", "-c", sql], capture_output=True, text=True)
    if r.returncode: raise SystemExit("psql failed: " + r.stderr)
    return r.stdout.strip()

def call(method, path, body=None, token=None, headers=None, raw=False):
    h = {"content-type": "application/json"}; h.update(headers or {})
    if token: h["authorization"] = "Bearer " + token
    data = body if raw else (json.dumps(body).encode() if body is not None else None)
    req = urllib.request.Request(BASE + path, data=data, method=method, headers=h)
    try:
        with urllib.request.urlopen(req) as r: return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        try: return e.code, json.loads(e.read() or b"{}")
        except Exception: return e.code, {}

fails = []
def check(name, cond, extra=""):
    print(("PASS " if cond else "FAIL ") + name + ((" :: " + str(extra)) if (extra and not cond) else ""))
    if not cond: fails.append(name)

def main():
    admin_url = DB.rsplit("/", 1)[0] + "/postgres?sslmode=disable"
    subprocess.run(["psql", admin_url, "-c", "DROP DATABASE IF EXISTS paysplit_e2e"], capture_output=True)
    subprocess.run(["psql", admin_url, "-c", "CREATE DATABASE paysplit_e2e"], capture_output=True, check=True)
    srv = ThreadingHTTPServer(("localhost", FAKE_PORT), Fake); threading.Thread(target=srv.serve_forever, daemon=True).start()
    env = dict(os.environ, DATABASE_URL=DB, JWT_SECRET="e2e-secret-e2e-secret-e2e-secret-0123", PORT=str(API_PORT), PAYSTACK_SECRET_KEY=SECRET,
               PAYSTACK_BASE_URL=f"http://localhost:{FAKE_PORT}", PAYSTACK_WEBHOOK_SECRET=SECRET, RATE_LIMIT_PER_MINUTE="1000")
    app = subprocess.Popen([BIN], env=env, stdout=open("/tmp/e2e_app.log", "w"), stderr=subprocess.STDOUT)
    try:
        for _ in range(40):
            try: urllib.request.urlopen(f"http://localhost:{API_PORT}/health"); break
            except Exception: time.sleep(0.25)
        def reg(email, name):
            s, r = call("POST", "/auth/register", {"full_name": name, "email": email, "password": "Passw0rdXyz", "phone": "+2348012345678"})
            assert s == 201, (s, r); return r["user"]["id"], r["tokens"]["access_token"]
        admin_id, admin_tok = reg("admin@e2e.test", "Admin One")
        user_id, user_tok = reg("sam@e2e.test", "Sam Salary")
        other_id, other_tok = reg("unverified@e2e.test", "Unverified User")
        psql(f"UPDATE users SET is_admin=TRUE, email_verified_at=NOW() WHERE id='{admin_id}'")
        psql(f"UPDATE users SET email_verified_at=NOW() WHERE id IN ('{user_id}','{other_id}')")
        psql(f"""INSERT INTO kyc_records(user_id,provider,verification_type,id_number_hash,id_number_last4,status,tier,verified_at)
                 VALUES('{user_id}','bytid','nin','h','1234','verified',1,NOW())""")
        for uid, num in ((user_id, "9990001111"), (other_id, "9990002222")):
            psql(f"""INSERT INTO salary_accounts(user_id,provider,account_name,account_number,bank_name,status,provisioned_at)
                     VALUES('{uid}','paystack','PaySplit/Test','{num}','Test Bank','active',NOW())""")
        # destinations
        sv = {}
        for n in ("Tithe", "Savings"):
            s, r = call("POST", "/wallets", {"name": n, "type": "savings"}, user_tok); assert s in (200, 201), (s, r); sv[n] = r.get("id") or r["wallet"]["id"]
        ben = {}
        for n, acct in (("Mother", "0000000001"), ("Brother", "0000000002")):
            bid = psql(f"""INSERT INTO beneficiaries(user_id,name,bank_name,bank_code,account_number,account_name,paystack_recipient_code)
                           VALUES('{user_id}','{n}','Test Bank','001','{acct}','{n} Acct','RCP_{acct}') RETURNING id""").splitlines()[0]
            ben[n] = bid
        rules = [
            {"name": "Tithe 10%", "rule_type": "percentage", "destination_type": "savings_wallet", "savings_wallet_id": sv["Tithe"], "percent": 10, "priority": 1},
            {"name": "Mother", "rule_type": "fixed", "destination_type": "beneficiary", "beneficiary_id": ben["Mother"], "fixed_amount_kobo": 10_000_000, "priority": 2},
            {"name": "Brother", "rule_type": "fixed", "destination_type": "beneficiary", "beneficiary_id": ben["Brother"], "fixed_amount_kobo": 5_000_000, "priority": 3},
            {"name": "Save 200k", "rule_type": "fixed", "destination_type": "savings_wallet", "savings_wallet_id": sv["Savings"], "fixed_amount_kobo": 20_000_000, "priority": 4},
        ]
        for rl in rules:
            s, r = call("POST", "/split-rules", rl, user_tok); check("create rule " + rl["name"], s in (200, 201), (s, r))

        # --- authorization ---
        s, _ = call("GET", "/admin/payins", token=user_tok); check("customer cannot reach admin API (403)", s == 403)
        s, _ = call("GET", "/admin/payins"); check("anonymous cannot reach admin API (401)", s == 401)
        s, r = call("POST", "/admin/payins", {"user_id": other_id, "amount_kobo": 1_000_000}, admin_tok); check("unverified user not eligible (422)", s == 422, (s, r))
        s, r = call("POST", "/admin/payins", {"user_id": user_id, "amount_kobo": 5}, admin_tok); check("tiny amount rejected (400)", s == 400, (s, r))

        # --- admin pay-in ---
        AMOUNT = 60_000_000  # NGN 600,000
        s, run = call("POST", "/admin/payins", {"user_id": user_id, "amount_kobo": AMOUNT}, admin_tok, {"Idempotency-Key": "k1"})
        check("admin pay-in initiated (201)", s == 201 and run.get("status") == "initiated", (s, run))
        s2, run2 = call("POST", "/admin/payins", {"user_id": user_id, "amount_kobo": AMOUNT}, admin_tok, {"Idempotency-Key": "k1"})
        check("same Idempotency-Key returns same run, no 2nd run", s2 == 200 and run2["id"] == run["id"] and psql("SELECT COUNT(*) FROM admin_payin_runs") == "1", (s2, run2))
        check("run NOT confirmed before webhook (no premature success)", psql("SELECT COUNT(*) FROM salary_payins") == "0")

        ref = run["provider_reference"]
        body = json.dumps({"event": "charge.success", "data": {"id": 777, "reference": ref, "status": "success", "amount": AMOUNT, "currency": "NGN"}}).encode()
        sig = hmac.new(SECRET.encode(), body, hashlib.sha512).hexdigest()
        s, _ = call("POST", "/webhooks/paystack", body, headers={"x-paystack-signature": "bad"}, raw=True); check("bad webhook signature rejected (401)", s == 401)
        for i in (1, 2):  # second delivery is a duplicate
            s, _ = call("POST", "/webhooks/paystack", body, headers={"x-paystack-signature": sig}, raw=True); check(f"webhook delivery {i} accepted", s == 200)
        time.sleep(1.0)

        check("exactly one confirmed salary pay-in", psql("SELECT COUNT(*)||':'||COALESCE(SUM(amount_kobo),0) FROM salary_payins WHERE status='confirmed'") == f"1:{AMOUNT}")
        check("admin run confirmed + linked to split run", psql(f"SELECT status||':'||(split_run_id IS NOT NULL) FROM admin_payin_runs WHERE id='{run['id']}'") == "confirmed:true")
        check("exactly one split run (no double-run)", psql("SELECT COUNT(*) FROM split_runs") == "1")
        s, detail = call("GET", f"/admin/payins/{run['id']}", token=admin_tok)
        check("admin can inspect run + per-rule breakdown", s == 200 and len(detail.get("split_items", [])) == 4, (s, detail))
        check("each beneficiary paid exactly once at provider", all(v == 1 for v in state["transfers"].values()) and len(state["transfers"]) == 2, state["transfers"])

        # --- money correctness ---
        check("every ledger transaction balances (debits = credits)", psql("""SELECT COUNT(*) FROM (SELECT ledger_transaction_id FROM ledger_entries GROUP BY 1
              HAVING SUM(CASE WHEN direction='debit' THEN amount_kobo ELSE -amount_kobo END)<>0) x""") == "0")
        check("salary account holds the remainder (NGN 190,000)", psql(f"""SELECT COALESCE(SUM(CASE WHEN e.direction='credit' THEN e.amount_kobo ELSE -e.amount_kobo END),0)
              FROM ledger_entries e JOIN ledger_accounts a ON a.id=e.account_id JOIN wallets w ON w.ledger_account_id=a.id
              JOIN ledger_transactions t ON t.id=e.ledger_transaction_id WHERE w.user_id='{user_id}' AND w.type='main' AND t.status IN ('pending','successful')""") == "19000000")
        s, d = call("GET", "/admin/overview", token=admin_tok); check("admin overview counts confirmed salary", s == 200 and d.get("confirmed_salary_paid_kobo") == AMOUNT, d)

        # --- read-endpoint sweep (catches SQL typing bugs that only appear on a real database) ---
        s, tx = call("GET", "/transactions", token=user_tok); check("GET /transactions", s == 200, (s, tx))
        items = tx.get("items") or tx.get("transactions") or []
        check("transaction history is not empty", len(items) > 0, tx)
        for path in ("/wallets", "/split-rules", "/splits", "/salary/account", "/notifications/", "/kyc/status", "/beneficiaries", "/auth/me"):
            s, r = call("GET", path, token=user_tok); check("GET " + path, s == 200, (s, r))
        for path in ("/transactions/statement.csv", "/transactions/statement.pdf"):
            req = urllib.request.Request(BASE + path, headers={"authorization": "Bearer " + user_tok})
            try:
                with urllib.request.urlopen(req) as r: ok, n = r.status == 200, len(r.read())
            except urllib.error.HTTPError as e: ok, n = False, e.code
            check("GET " + path, ok and n > 0, n)
        if items:
            tid = items[0]["id"]
            s, r = call("GET", f"/transactions/{tid}", token=user_tok); check("GET transaction detail", s == 200, (s, r))
            s, r = call("GET", f"/transactions/{tid}/receipt", token=user_tok); check("GET receipt", s in (200, 404, 422), (s, r))
        s, r = call("GET", f"/admin/users/{user_id}", token=admin_tok); check("admin user detail (wallets/rules/enums)", s == 200 and len(r.get("split_rules", [])) == 4 and r.get("id") == user_id, (s, str(r)[:300]))
        s, r = call("GET", "/admin/users?q=sam", token=admin_tok); check("admin user search", s == 200 and len(r["items"]) == 1, (s, r))
        s, r = call("GET", "/admin/salary-payins", token=admin_tok); check("admin salary history", s == 200 and len(r["items"]) == 1, (s, r))
        s, r = call("GET", "/admin/payins", token=admin_tok); check("admin pay-in run history", s == 200 and len(r["items"]) == 1, (s, r))
        # tenant isolation: another customer must not read this user's transaction
        if items:
            s, _ = call("GET", f"/transactions/{items[0]['id']}", token=other_tok); check("other user cannot read my transaction", s in (403, 404), s)

        # --- admin profile / password ---
        s, _ = call("PATCH", "/admin/me", {"full_name": "Admin Renamed"}, admin_tok); check("admin can update profile", s == 200)
        s, _ = call("POST", "/auth/change-password", {"current_password": "wrong", "new_password": "NewPassw0rd1"}, admin_tok); check("wrong current password rejected (401)", s == 401)
        s, _ = call("POST", "/auth/change-password", {"current_password": "Passw0rdXyz", "new_password": "NewPassw0rd1"}, admin_tok); check("password changed", s == 200)
        s, _ = call("POST", "/auth/login", {"email": "admin@e2e.test", "password": "Passw0rdXyz"}); check("old password no longer works", s == 401)
        s, _ = call("POST", "/auth/login", {"email": "admin@e2e.test", "password": "NewPassw0rd1"}); check("new password works", s == 200)
        check("audit trail has admin actions", int(psql("SELECT COUNT(*) FROM audit_logs WHERE action IN ('admin.payin.initiated','admin.profile_updated','auth.password_changed')")) == 3)
    finally:
        app.terminate(); srv.shutdown()
    print("\n%d failed" % len(fails) if fails else "\nALL E2E CHECKS PASSED")
    sys.exit(1 if fails else 0)

main()
