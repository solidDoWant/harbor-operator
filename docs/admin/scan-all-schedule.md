# Scan-all schedule

For: admins who want Harbor to scan every image again on a schedule. You know Kubernetes, Helm, Flux and Harbor's web interface.

Harbor scans an image when it is pushed, if the project asks for it. Harbor does not try a failed scan again. For example, a scan fails while the vulnerability database of the scanner is not available. The image then stays without a scan result. A project that blocks vulnerable images also blocks images without a scan result. The "scan all" job of Harbor scans every image again. A `HarborScanAllSchedule` sets the schedule of that job. It is the same schedule as in Harbor's web interface, under Interrogation Services, Vulnerability. Every field is in the [field reference](../user/crd-reference.md).

## The resource

```yaml
apiVersion: harbor.soliddowant.dev/v1alpha1
kind: HarborScanAllSchedule
metadata:
  name: nightly
  namespace: harbor-system
spec:
  connectionRef:
    name: harbor
  # Seconds, minutes, hours, day of month, month, day of week: 03:30 every day.
  schedule: "0 30 3 * * *"
```

`schedule` is a Harbor cron expression with six fields. The first field is the seconds. Harbor runs the schedule in the time zone of its job service, usually UTC.

`type` is the label that Harbor shows for the schedule: `Hourly`, `Daily`, `Weekly` or `Custom`. The default is `Custom`, and `Custom` needs `schedule`. If you set `Hourly`, `Daily` or `Weekly` and no `schedule`, the job runs at the times that Harbor's web interface uses: every hour on the hour, every day at 00:00, or every Sunday at 00:00.

Harbor has one scan-all schedule. The resource replaces the schedule that Harbor has, also a schedule that somebody set in the web interface. The operator puts back the schedule of the resource at each resync, also after somebody changes or removes it in Harbor. A second `HarborScanAllSchedule` for the same Harbor shows `Conflict` and changes nothing in Harbor.

Harbor needs a default scanner for the scan-all job. Without one, Harbor refuses every request about the schedule, and the resource shows `DeleteBlocked` with Harbor's message "No scanner is configured".

## Who can create one

The connection's `systemAllowedNamespaces` must admit the namespace of the resource. The connection's own namespace is always admitted. If the namespace is not admitted, the resource shows `NotAllowed` and the operator changes nothing in Harbor.

The credential of the connection needs the system permissions `scan-all:read`, `scan-all:create` and `scan-all:update`. The [required permissions](required-permissions.md) page lists them. If you manage the robot of the operator with a `HarborSystemRobot`, add them to its `systemPermissions`.

## Deletion

With the deletion policy `Delete` or `DeleteWithContents`, the operator removes the schedule from Harbor when you delete the resource. With `Orphan`, the schedule stays in Harbor. If the resource does not set `deletionPolicy`, the default of the connection applies. A resource that shows `Conflict` never owned the schedule, so its deletion does not change Harbor.

A connection that is deleted waits until the scan-all schedules that it admits are gone.
