#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Mask secrets in all log files of a directory, in place. A file that cannot be masked is deleted, and the exit code
# is 1. Publish the files only after exit code 0. Needs perl.
# Usage: scripts/redact-logs.sh DIR   (only a directory that has nothing but logs)
# Masked: values of key, token, password, secret, cookie and authorization fields, long hex strings (inform keys), JWTs, and the
# dev passwords of the scripts and compose files. Test: scripts/redact-logs-test.sh.
set -euo pipefail
dir="${1:?usage: redact-logs.sh DIR}"
[ -d "$dir" ] || exit 0
command -v perl > /dev/null || { echo "perl is required" >&2; exit 2; }

# When a value has no clear end, the rules mask too much: to lose log text is better than to miss a part of a secret.
# shellcheck disable=SC2016 # perl code
mask='
  use strict; use warnings;
  my $file = shift;
  open(my $in, "<:raw", $file) or die "$file: $!";
  my $s = do { local $/; <$in> } // "";
  close $in;

  my $field = qr/[\w.-]*(?:auth_?key|api_?key|_key|token|passw|passphrase|shadow|secret|csrf|cookie|credential|authorization)[\w-]*/i;
  my $sep = qr/\h*(?:=>|:=|[:=])\h*/;
  # JSON can have line breaks around the ":" of a quoted name; a log can have a prefix on each line.
  my $qsep = qr/\s*(?:=>|:=|[:=])(?:\h*\n[^"\x27\[{\n]*(?=["\x27\[{])|\s*)/;
  my $key = qr/$field(?<q>["\x27])$qsep|$field$sep/;
  my $dq = qr/"(?:[^"\\\n]|\\.)*+(?:"|$)/m;
  my $sq = qr/\x27(?:[^\x27\\\n]|\\.)*+(?:\x27|$)/m;
  my $eol = qr/(?<eol>(?<!\\)"[\h,}\]]*)?$/m; # a closing quote at the end of the line
  # The longest first: one password can be the start of a different one.
  my @fixed = sort { length($b) <=> length($a) } grep { length } split(/\n/, $ENV{REDACT_FIXED});
  my $fixed = join("|", map { quotemeta } @fixed);

  # First the known values: the rules below can cut a password that has spaces.
  $s =~ s/$fixed/[redacted]/g if @fixed;
  # Text inside a quoted string has escaped quotes, on any level, and some headers have more than one value or word:
  # mask the rest of the line. Keep a closing quote at its end, so that a file from "jq ." is still valid JSON.
  $s =~ s/($field(?:\\+["\x27]$sep|["\x27]?$sep(?:\\+["\x27]|(?=[\[{][^"\x27\n]*\\["\x27])))).*?$eol/$1 . "[redacted]" . ($+{eol} \/\/ "")/ge;
  $s =~ s/((?:cookie|authorization)\h*:\h*)[^"\x27\s\[{].*?$eol/$1 . "[redacted]" . ($+{eol} \/\/ "")/gie;
  # Array or object, also over more than one line. Without an end it goes to the end of the file.
  # The new value gets the quotes of the name, so that JSON is still valid.
  my $new = sub { my $q = $+{q} // ""; "$1$q\[redacted]$q" };
  $s =~ s/($key)(?<v>[\[{](?:$dq|$sq|[^\[\]{}"\x27]|(?&v))*+(?:[\]}]|\z))/$new->()/ge;
  $s =~ s/($key)$dq/$1"[redacted]"/g;
  $s =~ s/($key)$sq/$1\x27[redacted]\x27/g;
  $s =~ s/($key)[^\s"\x27\\,;{}\[\]][^\s"\x27\\,;{}]*/$new->()/ge;
  $s =~ s/\b((?:bearer|basic)\h+)[^\s"\x27,;\\\[]+/$1\[redacted]/gi;
  $s =~ s/eyJ[\w-]+(?:\.[\w-]+)+/[redacted]/g;
  $s =~ s/[0-9A-Fa-f]{32,}/[redacted]/g;

  open(my $out, ">:raw", $file) or die "$file: $!";
  print {$out} $s or die "$file: $!";
  close $out or die "$file: $!";
'
export REDACT_FIXED="unifi-dev-pass
root-dev-pass
unibridge-dev-pass
e2e-admin-pass-1234
E2e-Wifi-Key-4711
e2e-radius-secret
${UB_CTRL_PASS:-}"

# A list in a file, not a pipe into the loop: an error of find must stop the script.
list="$(mktemp)"
trap 'rm -f "$list"' EXIT
find "$dir" -type f -print0 > "$list"

rc=0
while IFS= read -r -d '' f; do
  if ! perl -e "$mask" "$f"; then
    echo "cannot mask $f: deleted" >&2
    rm -f "$f"
    rc=1
  fi
done < "$list"
exit "$rc"
