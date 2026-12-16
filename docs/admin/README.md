# harbor-operator for admins

For: people who install harbor-operator and connect it to Harbor. You know Kubernetes, Helm, Flux and Harbor's web interface.

- [Install and connect](install.md): install the chart, create the system robot and the `HarborConnection`.
- [Which Harbor credential to use](credentials.md): the robot permissions and the connection status reasons.
- [Namespace access, adoption and deletion](namespace-access.md): who may use what, and the security model.
- [System robots](system-robots.md): a robot with access to many projects, and its status reasons.
- [Scan-all schedule](scan-all-schedule.md): the schedule on which Harbor scans every image again.
- [Troubleshooting](troubleshooting.md): every condition reason with its cause and fix.
- [Metrics](metrics.md): the metrics the operator exports.
- [Required permissions](required-permissions.md): the Harbor permissions each resource kind needs (generated).
- [Chart values](chart-values.md): every Helm value (generated).

[`SPEC.md`](../../SPEC.md) has the full rules.
