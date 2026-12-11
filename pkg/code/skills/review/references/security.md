# Security and design reviews

Identify the assets, actors, permissions, data flows, and trust boundaries in scope. Check existing diagrams and security documentation against current code and deployment configuration. Separate observed controls from proposed controls and deployment assumptions. Ask about missing context only when it would materially change the assessment.

For a threat model, describe the system and prioritize risks by likely impact and exposure. For each risk, record the affected asset, existing protections, residual risk, and recommended mitigation or verification. Preserve existing IDs when updating a model and explain changes. Keep hypothetical risks separate from confirmed defects. Record risk acceptance only when documented.

## Verify implementation findings

Focus on the consequential trust boundaries in scope. Verify controls in code and configuration. Treat search matches, framework names, version numbers, and missing hardening as context that needs corroboration.

For each candidate, establish:

1. What the attacker controls and what access or preconditions are required.
2. How that input or state reaches the operation, citing source locations.
3. Which security property fails and the concrete impact.
4. What existing controls apply, and why they do not prevent this path.
5. What evidence would refute the finding or is still missing.

Attempt to refute reachability, attacker control, and impact before accepting the claim. Deduplicate by root cause while retaining affected paths. Confidence scores or agreement between reviewers do not establish exploitability.

## Report

Lead with confirmed findings ordered by impact and exploitability. Include a stable identifier, source location, affected revision when known, preconditions, evidence, existing controls, consequence, and a specific remediation. Justify severity using impact and required access. Redact secret values.

Keep unresolved candidates separate and state what evidence would settle each one. Summarize the components and revisions examined, material exclusions, and checks skipped or incomplete. If nothing is confirmed, scope that conclusion to the work completed.

Preserve the requested format, identifiers, and finding status.
