# Vulnerability and Severity Semantics

Shared vocabulary for both roles. Severity describes the technical capability actually obtained — not a vulnerability class name, not a CVSS score, not a tool label.

## What counts as a vulnerability

An exploitable defect that gives an attacker one of these capabilities: code or command execution; identity forgery; access to data that should not be readable (credentials, keys, PII, source, database contents); privilege escalation; lateral movement; persistence; denial of service.

Not a vulnerability: version number exposure, internal IP leaks, error messages without sensitive content, defects that are theoretically exploitable but practically unreachable.

Confirmed means reproduced: the reproduction is recorded and its output exists in a raw file. An unreproduced anomaly is an observation, written with `verification: pending_verification`.

## Severity

**Critical** — system control or arbitrary identity obtained: command/code execution on the target, a webshell that executes, SQLi reaching OS-level control, authentication bypass or login as another user, core credentials or signing keys leaked.

**High** — a critical path obtained without full control: database read without OS access, sensitive arbitrary file read, SSRF into metadata or internal services, vertical privilege escalation, bulk PII through IDOR, stored XSS that reaches an admin session, business logic trusted client-side, severe authentication flaws (arbitrary reset, permanent tokens, MFA bypass), escalation to root/SYSTEM after a foothold, NTLM hashes or Kerberos tickets or plaintext passwords.

**Medium** — valuable information or limited capability that needs another condition to matter: source or path disclosure, reflected/DOM XSS, non-sensitive CSRF, directory listing or traversal, low-privilege weak credentials, missing security headers, port-probing SSRF, limited-impact DoS.

**Low** — attacker-useful but harmless alone: version numbers with no associated issue, developer comments, enumerable usernames, unreachable theoretical defects, HTTP method enumeration.

## Confidence

| Confidence | Meaning |
|------------|---------|
| 90–100% | Reproduced and captured in raw output |
| 70–89% | Strong inference (exact version match, several sources agree) without reproduction |
| 50–69% | Partial match with uncertainty |
| <50% | Hypothesis, with the reason stated |

Scanner labels (nuclei severity, sqlmap risk) are coverage artifacts: quoted verbatim, never treated as a rating.