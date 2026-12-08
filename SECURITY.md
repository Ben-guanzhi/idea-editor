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

## 处置侧承诺（受理后的响应 SLA）

- **定级**：接收后 **7 日**内完成事件定级。
- **凭证轮换**：定级后 **72 小时**内启动（人类执行，AI 仅协调）。
- **披露决策**：定级后 **30 日**内完成披露决策（公开 advisory 或关闭说明）。

## 诚实边界（不承诺项）

- 不承诺 24/7 安全监控：安全报告通过 GitHub 私密渠道提交，检查为人工/触发式。
- 不承诺具体修复时限：修复发布随代码计划，无硬性修复承诺。
- 事件负责人当前为唯一维护者，备位机制落实前，事件按内部《事件响应 Runbook》手工执行。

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