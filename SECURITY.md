# Security Policy

## Supported Versions

| Version | Supported          |
| ------- | ------------------ |
| 0.1.x   | :white_check_mark: |
| < 0.1   | :x:                |

We only provide security fixes for the most recently released minor version.

## Reporting a Vulnerability

**Do not file a public issue for security problems.** Report via GitHub's
private channel instead:

- **GitHub Security Advisories**:
  https://github.com/Ben-guanzhi/idea-editor/security/advisories/new

Include: vulnerability type, trigger conditions, impact, and reproduction
steps (exploitation details not required).

## Disclosure Policy

- We acknowledge receipt within **72 hours**.
- Fixes are published together with release notes; advisories are filed
  on GitHub at the same time.
- No negotiated embargo periods — platform default security policy applies.

## Support Boundaries (honest)

- idea-editor is a personal open-source project with **no scheduled security
  audits**.
- Known boundary: the MCP stdio server (enabled with `IDEA_MCP=1`) is
  **read-only** and carries a sensitive-path blacklist (keyring /
  connections.json / .env / token / credential / secret paths never appear
  in tool output). A blacklist bypass should be reported via the channel
  above.
- Out of scope: Go runtime vulnerabilities (report to the Go team and
  upgrade on your own cadence).

## Contributing Under DCO

External contributions require a Developer Certificate of Origin — see
CONTRIBUTING.md. Each commit must carry `Signed-off-by` (`git commit -s`).