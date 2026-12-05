# PaySplit API Curl Examples

Base URL:

```bash
export BASE_URL="http://localhost:8080/api/v1"
```

## Auth

### Register
```bash
curl -s -X POST "$BASE_URL/auth/register" \
  -H "Content-Type: application/json" \
  -d '{
    "email": "user@example.com",
    "full_name": "Test User",
    "phone": "+2348012345678",
    "password": "StrongPass123"
  }'
```

### Login
```bash
curl -s -X POST "$BASE_URL/auth/login" \
  -H "Content-Type: application/json" \
  -d '{"email":"user@example.com","password":"StrongPass123"}'
```

Save token:
```bash
export TOKEN="<access_token>"
```

### Me
```bash
curl -s "$BASE_URL/auth/me" -H "Authorization: Bearer $TOKEN"
```

### Refresh
```bash
curl -s -X POST "$BASE_URL/auth/refresh" \
  -H "Content-Type: application/json" \
  -d '{"refresh_token":"<refresh_token>"}'
```

### Logout
```bash
curl -s -X POST "$BASE_URL/auth/logout" \
  -H "Content-Type: application/json" \
  -d '{"refresh_token":"<refresh_token>"}'
```

### Forgot password
```bash
curl -s -X POST "$BASE_URL/auth/forgot-password" \
  -H "Content-Type: application/json" \
  -d '{"email":"user@example.com"}'
```

### Reset password
```bash
curl -s -X POST "$BASE_URL/auth/reset-password" \
  -H "Content-Type: application/json" \
  -d '{"token":"<reset_token>","new_password":"NewStrongPass123"}'
```

## KYC (Dojah sandbox)

### Verify NIN/BVN
```bash
curl -s -X POST "$BASE_URL/kyc/verify" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "type":"nin",
    "id_number":"12345678901",
    "first_name":"Test",
    "last_name":"User",
    "date_of_birth":"1990-01-01"
  }'
```

### KYC status
```bash
curl -s "$BASE_URL/kyc/status" -H "Authorization: Bearer $TOKEN"
```

### KYC history
```bash
curl -s "$BASE_URL/kyc/history" -H "Authorization: Bearer $TOKEN"
```

## Wallets

### List wallets
```bash
curl -s "$BASE_URL/wallets" -H "Authorization: Bearer $TOKEN"
```

### Create savings wallet
```bash
curl -s -X POST "$BASE_URL/wallets" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"Emergency Savings","type":"savings","currency":"NGN"}'
```

### Get wallet
```bash
curl -s "$BASE_URL/wallets/<wallet_id>" -H "Authorization: Bearer $TOKEN"
```

### Wallet transactions
```bash
curl -s "$BASE_URL/wallets/<wallet_id>/transactions?limit=50&offset=0" \
  -H "Authorization: Bearer $TOKEN"
```

## Beneficiaries

### List banks (Paystack)
```bash
curl -s "$BASE_URL/banks" -H "Authorization: Bearer $TOKEN"
```

### Resolve account
```bash
curl -s -X POST "$BASE_URL/banks/resolve" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"bank_code":"058","account_number":"0123456789"}'
```

### Create beneficiary
```bash
curl -s -X POST "$BASE_URL/beneficiaries" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "name":"Mum",
    "relationship":"mother",
    "bank_name":"GTBank",
    "bank_code":"058",
    "account_number":"0123456789",
    "account_name":"MUM ACCOUNT NAME"
  }'
```

### List beneficiaries
```bash
curl -s "$BASE_URL/beneficiaries" -H "Authorization: Bearer $TOKEN"
```

## Split rules

### Create percentage rule (10% to savings)
```bash
curl -s -X POST "$BASE_URL/split-rules" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "name":"Save 10%",
    "rule_type":"percentage",
    "destination_type":"savings_wallet",
    "savings_wallet_id":"<savings_wallet_id>",
    "percent":10,
    "priority":1,
    "is_active":true,
    "pay_cycle_frequency":"monthly"
  }'
```

### Create fixed rule to beneficiary
```bash
curl -s -X POST "$BASE_URL/split-rules" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "name":"Mum allowance",
    "rule_type":"fixed",
    "destination_type":"beneficiary",
    "beneficiary_id":"<beneficiary_id>",
    "fixed_amount_kobo":10000000,
    "priority":2,
    "is_active":true,
    "pay_cycle_frequency":"monthly"
  }'
```

### Preview split (600,000 NGN)
```bash
curl -s -X POST "$BASE_URL/split-rules/preview" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"amount_kobo":60000000,"currency":"NGN"}'
```

### Manual split execution
```bash
curl -s -X POST "$BASE_URL/splits/execute" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"amount_kobo":60000000,"currency":"NGN","idempotency_key":"salary-2026-12-01"}'
```

### List split runs
```bash
curl -s "$BASE_URL/splits?limit=20&offset=0" -H "Authorization: Bearer $TOKEN"
```

## Payments (Paystack test)

### Initialize deposit
```bash
curl -s -X POST "$BASE_URL/payments/initialize" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"amount_kobo":60000000,"currency":"NGN"}'
```

### Verify payment (server-side check)
```bash
curl -s "$BASE_URL/payments/verify?reference=<paystack_reference>" \
  -H "Authorization: Bearer $TOKEN"
```

## Transactions

### List transactions
```bash
curl -s "$BASE_URL/transactions?limit=50&offset=0" -H "Authorization: Bearer $TOKEN"
```

### Get transaction
```bash
curl -s "$BASE_URL/transactions/<transaction_id>" -H "Authorization: Bearer $TOKEN"
```

### Receipt
```bash
curl -s "$BASE_URL/transactions/<transaction_id>/receipt" -H "Authorization: Bearer $TOKEN"
```

### CSV statement
```bash
curl -s "$BASE_URL/transactions/statement.csv?from=2026-01-01T00:00:00Z&to=2026-12-31T23:59:59Z" \
  -H "Authorization: Bearer $TOKEN" -o statement.csv
```
