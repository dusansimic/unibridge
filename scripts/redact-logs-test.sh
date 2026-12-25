#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Test of scripts/redact-logs.sh. All values are made up. Each secret has the text "S3" or is a long hex string.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
dir="$tmp/logs"
mkdir "$dir"

cat > "$dir/secrets.log" <<'LOG'
{"x_authkey":"00112233445566778899aabbccddeeff","mac":"02:00:00:00:00:01"}
"syslog_key": "S3-key"
X-Csrf-Token: S3aaaaaa-1111-4222-8333-abcdefabcdef
Set-Cookie: TOKEN=S3.opaque_9; path=/
Cookie: lang=en; unifises=S3session
< cookie: a=b; TOKEN=S3second
Authorization: Bearer S3bearer
{"headers":{"Cookie":["lang=en; unifises=S3array"]}}
{"headers":{"X-Csrf-Token":["S3csrf","S3csrf2"]}}
{"body":"{\"token\":[\"S3escaped-array\"]}"}
token=S3abc
error="controller answered 400: \"token=\\\"S3 opaque-123\\\"\""
inform failed: token=\"S3opaque-1\" next
inform failed: {\\\"token\\\":\\\"S3opaque-2\\\"}
Authorization: S3custom S3two
{"Authorization":"S3json","x_passphrase":"S3wifi","password_hash":"$6$S3hash","api_key":"S3api","next":"kept-9"}
token => S3arrow, secretKey := "S3assign" kept-10
{"password":"S3 with spaces and \" quote S3"}
password='S3 single quoted'
{"body":"{\"access_token\":\"S3-escaped\",\"password\": \"S3 two words\"}"}
{"body":"{\"password\":\"foo'barS3\"}"}
{"body":"{\"password\":\"foo\\\"barS3\"}"}
{"body":"{\"password\":\"foo\\\\barS3\"}"}
{"b":"{\\\"c\\\":\\\"{\\\\\\\"token\\\\\\\":\\\\\\\"S3deep\\\\\\\"}\\\"}"}
{"password":"a'S3\\\"S3\\\\","next":"kept-1"}
mgmt_cfg: authkey=ffeeddccbbaa99887766554433221100\nuse_aes_gcm=true
{
  "X-Csrf-Token": [
    "S3line1",
    "S3li]ne2"
  ],
  "kept": "kept-2"
}
ctl-1  |   "Cookie": [
ctl-1  |     "lang=en; unifises=S3prefixed"
ctl-1  |   ], "kept": "kept-3"
ctl-1  | "Set-Cookie": ["TOKEN=S3open",
ctl-1  |   "S3closed"]
kept-4
ctl-1  | "Set-Cookie": ["prefs=[en]; Path=/",
ctl-1  |   "unifises=S3brackets; Path=/; Secure"]
kept-5
{"cookies":{"a":[1,"S3}]"],"b":{"c":"S3obj"}},"next":"kept-6"}
{"tokens":[["S3nested"],["S3nested2"]],"next":"kept-7"}
{"pass_word":"kept-8","password":""}
{"time":"2027-01-01T00:00:00Z","level":"WARN","msg":"inform failed","unit":"kept-11","target":"kept-12","error":"controller answered 400: \"{\\\"x_authkey\\\":\\\"S3log\\\",\\\"n\\\":1}\""}
{"level":"DEBUG","msg":"ignored effect","text":"capability=notif\nauthkey=ffeeddccbbaa99887766554433221100\nuse=1","unit":"kept-13"}
{"level":"WARN","msg":"kept-14","error":"remote: \"Bearer S3log2\"","password":"S3log3","driver":"kept-15"}
login with unibridge-dev-pass failed S-ok
jwt eyJhbGciOiJub25lIn0.eyJTMyI6MX0.c2ln
custom p@ss, w|rd S3&1 end
password=p@ss, w|rd S3&1 end
LOG
cat > "$dir/plain.log" <<'LOG'
event unit=e2e-sw/1 kind=plan.held cfgversion=c06ea87b62d84bc2
{"id":"3","port_idx":3,"native_networkconf_id":"16daa987-1344-4704-a7dd-da4618b19822"}
{"name":"token_1","msg":"no token in this text"}
LOG
# An event list as "jq ." writes it. Each body is in an event as it is, quoted one time and quoted two times.
jq -n '[{token: "S3a", next: 1}, {tokens: ["S3b", "S}]3"]}, {cookies: {a: "S3}c"}}, "token=S3d", "token=\"S3 e\"",
    "password=\u0027S3 f\u0027", "Authorization: Bearer S3g", "Authorization: S3 h", "Cookie: a=b; TOKEN=S3i",
    "Set-Cookie: TOKEN=S3j; Path=/", "secret: [S3k, S3l]", {headers: {"X-Csrf-Token": ["S3m"]}}]
  | map(if type == "string" then . else tojson end) | {events: [.[] | (., tojson, (tojson | tojson))
  | {kind: "error", message: "inform failed: \(.)", data: {password: "S3", n: 1}}]}' > "$dir/events.json"
# One document in different layouts: each secret field gets "[redacted]", and all other data stays the same.
jq -n '["S3a", "", "S3 \" b", "S3\\", "S3]}", "[S3", "S3\u0027c", "S3: d, e", 53535353, true, null, [], ["S3a"], ["S3]", "{S3"],
    [["S3"], {a: "S3"}], {a: "S3", b: ["S3\"}"]}, {token: "S3"}, {token: ["S3"], n: 1}] as $secrets
  | [$secrets[] | {n: 1, a: {token: ., mac: "kept"}, "X-Csrf-Token": ., list: [{Cookie: .}, "kept"], x_authkey: ., z: "kept"}]' > "$tmp/doc.json"
jq -c . "$tmp/doc.json" > "$dir/doc-line.json"
jq . "$tmp/doc.json" > "$dir/doc-lines.json"
sed 's/": /":\n    /' "$dir/doc-lines.json" > "$dir/doc-value-below.json"
sed 's/": /"\n  :\n\n/' "$dir/doc-lines.json" > "$dir/doc-colon-below.json"
sed 's/": /" : /' "$dir/doc-lines.json" | tr '\n' '\r' | sed 's/\r/\r\n/g' > "$dir/doc-crlf.json"
cp "$dir/plain.log" "$tmp/plain.want" # not in the directory that is masked
UB_CTRL_PASS='p@ss, w|rd S3&1' "$here/redact-logs.sh" "$dir"

fail=0
if grep -nE 'S3|[0-9a-f]{32}|eyJ|dev-pass|p@ss' "$dir/secrets.log" "$dir/events.json"; then echo "FAIL: a secret is not masked" >&2; fail=1; fi
for want in '"mac":"02:00:00:00:00:01"' '"next":"kept-1"' kept-{2,3,4,5,6,7,8,9,10,11,12,13,14,15} 'use_aes_gcm=true' 'S-ok' 'end'; do
  grep -qF -- "$want" "$dir/secrets.log" || { echo "FAIL: masked too much: $want" >&2; fail=1; }
done
# The JSON log lines of unibridge stay valid.
[ "$(grep '"msg"' "$dir/secrets.log" | jq -r .msg | wc -l)" -eq 3 ] || { echo "FAIL: broken JSON log line" >&2; fail=1; }
jq -e '.events | length == 36 and all(.[]; .kind == "error" and .data.n == 1 and (.message | startswith("inform failed: ")))' "$dir/events.json" > /dev/null || { echo "FAIL: broken JSON" >&2; fail=1; }
jq -S 'map(.a.token = "[redacted]" | ."X-Csrf-Token" = "[redacted]" | .list[0].Cookie = "[redacted]" | .x_authkey = "[redacted]")' \
  "$tmp/doc.json" > "$tmp/doc.want"
for f in "$dir"/doc-*.json; do
  jq -S . "$f" | diff "$tmp/doc.want" - > "$tmp/doc.diff" || { echo "FAIL: $(basename "$f")" >&2; head -20 "$tmp/doc.diff" >&2; fail=1; }
done
diff "$tmp/plain.want" "$dir/plain.log" || { echo "FAIL: changed text without secrets" >&2; fail=1; }
# A password that starts with a known one must be masked completely.
mkdir "$tmp/overlap"
echo 'login with unibridge-dev-pass S3suffix failed, password=unibridge-dev-pass S3suffix' > "$tmp/overlap/a.log"
UB_CTRL_PASS='unibridge-dev-pass S3suffix' "$here/redact-logs.sh" "$tmp/overlap"
if grep -n 'S3' "$tmp/overlap/a.log"; then echo "FAIL: a part of a password is not masked" >&2; fail=1; fi
# An error must give a bad exit code, so that nobody publishes the files.
if bash -c 'find() { return 1; }; export -f find; "$0" "$1"' "$here/redact-logs.sh" "$dir" 2> /dev/null; then
  echo "FAIL: an error of find is ignored" >&2
  fail=1
fi
[ "$fail" -eq 0 ] && echo "redact-logs: ok"
exit "$fail"
