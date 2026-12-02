---
id: labels_annotations
sidebar_position: 290
title: Labels and Annotations
---

# Labels and Annotations
<!-- SPDX-License-Identifier: CC-BY-4.0 -->

Resources in Kubernetes are organized in a flat structure, with no hierarchical
information or relationship between them. However, such resources and objects
can be linked together and put in relationship through *labels* and
*annotations*.

:::info
    For more information, see the Kubernetes documentation on
    [annotations](https://kubernetes.io/docs/concepts/overview/working-with-objects/annotations/) and
    [labels](https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/).
:::

In brief:

- An annotation is used to assign additional non-identifying information to
  resources with the goal of facilitating integration with external tools.
- A label is used to group objects and query them through the Kubernetes native
  selector capability.

You can select one or more labels or annotations to use
in your CloudNativePG deployments. Then you need to configure the operator
so that when you define these labels or annotations in a cluster's metadata,
they're inherited by all resources created by it (including pods).

:::note
    Label and annotation inheritance is the technique adopted by CloudNativePG
    instead of alternative approaches such as pod templates.
:::

## Predefined labels

CloudNativePG manages the following predefined labels:

`cnpg.io/backupDate`
: The date of the backup in ISO 8601 format (`YYYYMMDD`).
  This label is available only on `VolumeSnapshot` resources.

`cnpg.io/backupName`
: Backup identifier.
  This label is available only on `VolumeSnapshot` resources.

`cnpg.io/backupMonth`
: The year/month when a backup was taken.
  This label is available only on `VolumeSnapshot` resources.

`cnpg.io/backupTimeline`
: The timeline of the instance when a backup was taken.
  This label is available only on `VolumeSnapshot` resources.

`cnpg.io/backupYear`
: The year a backup was taken.
  This label is available only on `VolumeSnapshot` resources.

`cnpg.io/cluster`
: Name of the cluster.

`cnpg.io/immediateBackup`
: Applied to a `Backup` resource if the backup is the first one created from
  a `ScheduledBackup` object having `immediate` set to `true`.

`cnpg.io/instanceName`
: Name of the PostgreSQL instance (replaces the old and
  deprecated `postgresql` label).

`cnpg.io/jobRole`
: Role of the job (that is, `major-upgrade`)

`cnpg.io/majorVersion`
: Integer PostgreSQL major version of the backup's data directory (for example, `17`).
This label is available only on `VolumeSnapshot` resources.

`cnpg.io/onlineBackup`
: Whether the backup is online (hot) or taken when Postgres is down (cold).
  This label is available only on `VolumeSnapshot` resources.

`cnpg.io/podRole`
: Distinguishes pods dedicated to pooler deployment from those used for
  database instances.

`cnpg.io/poolerName`
: Name of the PgBouncer pooler.

`cnpg.io/pvcRole`
: Purpose of the PVC, such as `PG_DATA` or `PG_WAL`.

`cnpg.io/reload`
: Available on `ConfigMap` and `Secret` resources. When set to `true`,
  a change in the resource is automatically reloaded by the operator.

`cnpg.io/userType`
: Specifies the type of PostgreSQL user associated with the
  `Secret`, either `superuser` (Postgres superuser access) or `app`
  (application-level user in CloudNativePG terminology), and is limited to the
  default users created by CloudNativePG (typically `postgres` and `app`).

`role` - **deprecated**
:  Role of the instance running in a pod: `primary`, `replica`, or
   `unhealthy`. The `unhealthy` value is transient: the operator sets
   it on the old primary during a failover or switchover and clears it
   automatically once the transition completes. This label is deprecated,
   you should use `cnpg.io/instanceRole` instead.

`cnpg.io/scheduled-backup`
:  When available, name of the `ScheduledBackup` resource that created a given
   `Backup` object.

`cnpg.io/instanceRole`
: Role of the instance running in a pod: `primary`, `replica`, or
  `unhealthy`. The `unhealthy` value is transient: the operator sets
  it on the old primary during a failover or switchover and clears it
  automatically once the transition completes.

`app.kubernetes.io/managed-by`
: Name of the manager. It will always be `cloudnative-pg`.
  Available across all CloudNativePG managed resources.

`app.kubernetes.io/name`
: Name of the application. It will always be `postgresql`.
  Available on pods, jobs, deployments, services, persistentVolumeClaims, volumeSnapshots,
  podDisruptionBudgets, podMonitors.

`app.kubernetes.io/component`
: Name of the component (`database`, `pooler`, ...).
  Available on pods, jobs, deployments, services, persistentVolumeClaims, volumeSnapshots,
  podDisruptionBudgets, podMonitors.

`app.kubernetes.io/instance`
: Name of the owning `Cluster` resource.
  Available on pods, jobs, deployments, services, volumeSnapshots, podDisruptionBudgets, podMonitors.

`app.kubernetes.io/version`
: Major version of PostgreSQL.
  Available on pods, jobs, services, volumeSnapshots, podDisruptionBudgets, podMonitors.

## Predefined annotations

CloudNativePG manages the following predefined annotations:

`container.apparmor.security.beta.kubernetes.io/*`
:   Name of the AppArmor profile to apply to the named container.
    See [AppArmor](security.md#restricting-pod-access-using-apparmor)
    for details.

`cnpg.io/backupEndTime`
: The time a backup ended.
  This annotation is available only on `VolumeSnapshot` resources.

`cnpg.io/backupEndWAL`
: The WAL at the conclusion of a backup.
  This annotation is available only on `VolumeSnapshot` resources.

`cnpg.io/backupStartTime`
: The time a backup started.

`cnpg.io/backupStartWAL`
: The WAL at the start of a backup.
  This annotation is available only on `VolumeSnapshot` resources.

`cnpg.io/bootstrapPending`
:   Set to `true` by the operator on an instance pod created with the
    `bootstrap-instance` init container, and removed once that container has
    completed successfully. When a backup tool restores the pod as it was, the
    init container runs again without it, so it leaves the volumes untouched.

`cnpg.io/coredumpFilter`
:   Filter to control the coredump of Postgres processes, expressed with a
    bitmask. By default it's set to `0x31` to exclude shared memory
    segments from the dump. See [PostgreSQL core dumps](troubleshooting.md#postgresql-core-dumps)
    for more information.

`cnpg.io/clusterManifest`
:   Manifest of the `Cluster` owning this resource (such as a PVC). This label
    replaces the old, deprecated `cnpg.io/hibernateClusterManifest` label.

`cnpg.io/fencedInstances`
:   List of the instances that need to be fenced, expressed in JSON format.
    The whole cluster is fenced if the list contains the `*` element.

`cnpg.io/forceLegacyBackup`
:   Applied to a `Cluster` resource for testing purposes only, to
    simulate the behavior of `barman-cloud-backup` prior to version 3.4 (Jan 2023)
    when the `--name` option wasn't available.

`cnpg.io/hash`
:   The hash value of the resource.

`cnpg.io/hibernation`
:   Applied to a `Cluster` resource to control the [declarative hibernation feature](declarative_hibernation.md).
    Allowed values are `on` and `off`.

`cnpg.io/managedSecrets`
:   Pull secrets managed by the operator and automatically set in the
    `ServiceAccount` resources for each Postgres cluster.

`cnpg.io/nodeSerial`
:   On a pod resource, identifies the serial number of the instance within the
    Postgres cluster.

`cnpg.io/operatorVersion`
:   Version of the operator.

`cnpg.io/passwordPassthrough`
:   When set to `enabled` on a basic-auth `Secret` consumed by the
    operator (superuser, application user, or a managed-role password
    secret), the operator forwards the password value verbatim in the
    `CREATE`/`ALTER ROLE` statement instead of SCRAM-SHA-256 encoding
    it operator-side. PostgreSQL then encodes the value according to its
    own `password_encryption` setting. See [Opting out of operator-side encoding](declarative_role_management.md#opting-out-of-operator-side-encoding).

`cnpg.io/pgControldata`
:   Output of the `pg_controldata` command. This annotation replaces the old,
    deprecated `cnpg.io/hibernatePgControlData` annotation.

`cnpg.io/podEnvHash`
:   Deprecated, as the `cnpg.io/podSpec` annotation now also contains the pod environment.

`cnpg.io/podPatch`
:   Annotation can be applied on a `Cluster` resource.

    When set to a JSON-patch formatted patch, the patch will be applied to the
    instance Pods. The patch can modify any field of the Pod specification,
    including security-sensitive fields. The operator validates only that the
    patch is syntactically correct and applicable.

    As with all Cluster fields that affect Pod specifications, enforcement of
    security constraints is delegated to the Kubernetes admission control chain.
    See the
    [Trust Model and Security Boundaries](security.md#trust-model-and-security-boundaries)
    section for details.

    **⚠️ WARNING:** This feature may introduce discrepancies between the
    operator's expectations and Kubernetes behavior. Use with caution and only as a
    last resort.

    **IMPORTANT**: adding or changing this annotation won't trigger a rolling deployment
    of the generated Pods. The latter can be triggered manually by the user with
    `kubectl cnpg restart`.

`cnpg.io/podSpec`
:   Snapshot of the `spec` of the pod generated by the operator. This annotation replaces
    the old, deprecated `cnpg.io/podEnvHash` annotation.

`cnpg.io/poolerSpecHash`
:   Hash of the pooler resource.

`cnpg.io/position`
:   Position of the primary in the WAL, set by the instance manager on the
    primary `Lease` object. It must not be edited, and can only be removed as
    described in [Promotion held back](failover.md#promotion-held-back).
    See [Position of the primary](failover.md#position-of-the-primary) for details.

`cnpg.io/pvcStatus`
:   Current status of the PVC: `initializing`, `ready`, or `detached`.

`cnpg.io/reconcilePodSpec`
:   Annotation can be applied to a `Cluster` or `Pooler` to prevent restarts.

    When set to `disabled` on a `Cluster`, the operator prevents instances
    from restarting due to changes in the PodSpec. This includes changes to:

      - Topology or affinity
      - Scheduler
      - Volumes or containers

    When set to `disabled` on a `Pooler`, the operator restricts any modifications
    to the deployment specification, except for changes to `spec.instances`.

`cnpg.io/reconciliationLoop`
:   When set to `disabled` on a `Cluster`, the operator prevents the
    reconciliation loop from running.

`cnpg.io/reloadedAt`
:   Contains the latest cluster `reload` time. `reload` is triggered by the user through a plugin.

`cnpg.io/rotatePassword`
:   When set to any value on a `DatabaseRole` whose password the operator
    generates, it asks for that password to be rotated immediately, regardless
    of its renewal deadline. The operator removes the annotation once the
    rotation has happened, so it is a one-shot request. See
    [Manual rotation](declarative_role_management.md#manual-rotation).

`cnpg.io/skipEmptyWalArchiveCheck`
:   When set to `enabled` on a `Cluster` resource, the operator disables the check
    that ensures that the WAL archive is empty before writing data. Use at your own
    risk. Allowed values are `enabled` and `disabled`. Any other value keeps the
    check enabled, and creating or updating the `Cluster` returns a warning.

`cnpg.io/skipWalArchiving`
:   When set to `enabled` on a `Cluster` resource, the operator disables WAL archiving.
    This will set `archive_mode` to `off` and require a restart of all PostgreSQL
    instances. Use at your own risk.

`cnpg.io/snapshotStartTime`
:   The time a snapshot started.

`cnpg.io/snapshotEndTime`
:   The time a snapshot was marked as ready to use.

`cnpg.io/validation`
:   When set to `disabled` on a CloudNativePG-managed custom resource, the
    validation webhook allows all changes without restriction.

    **⚠️ WARNING:** Disabling validation may permit unsafe or destructive
    operations. Use this setting with caution and at your own risk.

`cnpg.io/volumeSnapshotDeadline`
:   Applied to `Backup` and `ScheduledBackup` resources, allows you to control
    how long the operator should retry recoverable errors before considering the
    volume snapshot backup failed. In minutes, defaulting to 10.

`kubectl.kubernetes.io/restartedAt`
:   When available, the time of last requested restart of a Postgres cluster.

`alpha.cnpg.io/unrecoverable`
:   Experimental annotation applied to a `Pod` running a PostgreSQL instance.
    It instructs the operator to delete the `Pod` and all its associated PVCs.
    The instance will then be recreated according to the configured join
    strategy. The annotation is honored regardless of the instance's state, so
    it also takes effect on a `Pod` that is Pending, Running but not ready, or
    Terminating. When a Terminating `Pod` has passed its deletion deadline (the
    deletion request time plus its termination grace period), the operator force
    removes it so that its PVCs can be deleted and the instance recreated. This
    annotation can only be used on instances that are neither the current primary
    nor the designated target primary, which stay excluded even when marked
    unrecoverable.

    **⚠️ WARNING:** Force removing a `Pod` on an unreachable node does not stop
    any process that might still be running there, and whether the underlying
    volumes are detached depends on the storage driver. This is acceptable for
    this annotation, whose contract already forfeits the instance's data.

## Prerequisites

By default, no label or annotation defined in the cluster's metadata is
inherited by the associated resources.
To enable label/annotation inheritance, follow the
instructions provided in [Operator configuration](operator_conf.md).

The following continues from that example and limits it to the following:

- Annotations: `categories`
- Labels: `app`, `environment`, and `workload`

:::note
    Feel free to select the names that most suit your context for both
    annotations and labels. You can also use wildcards
    in naming and adopt strategies like using `mycompany/*` for all labels
    or setting annotations starting with `mycompany/` to be inherited.
:::

## Defining cluster's metadata

When defining the cluster, before any resource is deployed, you can
set the metadata as follows:

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: cluster-example
  annotations:
    categories: database
  labels:
    environment: production
    workload: database
    app: sso
spec:
     # ... <snip>
```

Once the cluster is deployed, you can verify, for example, that the labels
were correctly set in the pods:

```shell
kubectl get pods --show-labels
```

## Labels and annotations per kind of object

`inheritedMetadata` and the inherited labels and annotations reach every
object of the cluster. When a label or an annotation is meant for some kinds
of objects only, set it in `metadataPropagation`: a list of rules, each naming
the kinds of objects it targets, and the labels and annotations to put on
them.

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: cluster-example
spec:
  metadataPropagation:
    - targets: [pgPods]
      annotations:
        vault.hashicorp.com/agent-inject: "true"
    - targets: [services]
      annotations:
        external-dns.kubernetes.io/hostname: cluster-example.example.com
    - targets: [persistentVolumeClaims]
      annotations:
        resize.topolvm.io/storage_limit: 200Gi
    - targets: [secrets]
      annotations:
        replicator.v1.mittwald.de/replicate-to: "app,batch"
     # ... <snip>
```

A cluster accepts the following targets:

- `pgPods`: the PostgreSQL instance pods, from their creation: the
  initialization, join, or recovery of an instance runs in an init container
  of its pod.
- `majorUpgradePods`: the pods of the major upgrade job.
- `allPods`: both kinds of pods.
- `services`: the default services (`-rw`, `-ro`, `-r`, and `-any`) and the
  additional managed services, on top of their own `serviceTemplate`.
- `persistentVolumeClaims`: the data, WAL, and tablespace PVCs.
- `secrets`: the secrets the operator creates for the cluster: credentials,
  CA and certificates, and pull secret.
- `podDisruptionBudgets`: the pod disruption budgets.
- `all`: every object the operator creates for the cluster.

When several rules give the same key to an object, the most specific target
wins, whatever the order of the rules: a kind of pod over `allPods`, any kind
over `all`. Two rules giving the same key two values on the same target are
refused by the webhook.

On a given object, the rules apply on top of `inheritedMetadata` and of the
cluster's own labels and annotations selected by `INHERITED_LABELS` and
`INHERITED_ANNOTATIONS`. The labels and annotations the operator sets itself
(the `cnpg.io` domain and its subdomains, and the `app.kubernetes.io` labels it
fills) are never taken from a rule: the webhook warns about them. Instance
pods, services, PVCs, secrets, and pod disruption budgets are updated in
place, without a restart; the major upgrade pods get their metadata when the
job is created. The CA and certificate secrets the operator generates get the
cluster's metadata like the other objects; the secrets provided in the
cluster spec are left untouched.

A pooler takes the same rules, for its own objects:

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: Pooler
metadata:
  name: pooler-example-rw
spec:
  cluster:
    name: cluster-example
  metadataPropagation:
    - targets: [poolerDeployments]
      annotations:
        reloader.stakater.com/auto: "true"
    - targets: [poolerPods]
      labels:
        sidecar.istio.io/inject: "false"
     # ... <snip>
```

A pooler accepts the following targets:

- `poolerPods`: the pods of the pooler.
- `poolerDeployments`: the deployment of the pooler.
- `services`: the service of the pooler.
- `secrets`: the pull secret the operator creates for the pooler.
- `all`: every object the operator creates for the pooler, including its
  service account, role, role binding, and pod monitor.

The rules apply on top of the metadata of the pod template for `poolerPods`,
and of the service template for `services`. The deployment, the service, the
pull secret, the service account, and the pod monitor are updated in place; the role and the
role binding get their metadata when they are created. A change of the
metadata of the pods rolls them out, as any change of the pod template does.
A service account named in `serviceAccountName` is left untouched.

A scheduled backup takes rules for the `backups` target, put on the backups
it creates, on top of its annotations selected by `INHERITED_ANNOTATIONS`. A
backup takes rules for the `volumeSnapshots` target, put on its volume
snapshots, on top of the metadata they get from their PVC, from the
`backup.volumeSnapshot` labels and annotations of the cluster, and, when the
cluster owns them, from the cluster:

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: ScheduledBackup
metadata:
  name: backup-example
spec:
  schedule: "0 0 0 * * *"
  method: volumeSnapshot
  cluster:
    name: cluster-example
  metadataPropagation:
    - targets: [backups]
      labels:
        retention: daily
```

Backups and volume snapshots get their metadata when they are created. The
backups created by a scheduled backup carry no rule of their own: their
volume snapshots get the default and mandatory metadata only.

## Default and mandatory labels and annotations

Two settings of the [operator configuration](operator_conf.md) put labels and
annotations on the objects of every `Cluster`, `Pooler`, `ScheduledBackup`,
and `Backup`, or of the kinds of resources a rule names:

- `DEFAULT_METADATA`: applied when the resource does not set the key, a value
  the resource can replace.
- `MANDATORY_METADATA`: always applied, replacing the value set by the
  resource. The webhook warns when a value set by the resource is replaced.

Each setting is a YAML list of rules. A rule names the kinds of objects it
targets, and the labels and annotations to put on them:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: cnpg-controller-manager-config
  namespace: cnpg-system
data:
  MANDATORY_METADATA: |
    - targets: [all]
      labels:
        cost-centre: dbaas
  DEFAULT_METADATA: |
    - targets: [allPods]
      labels:
        team: unassigned
    - targets: [pgPods]
      annotations:
        karpenter.sh/do-not-disrupt: "true"
```

The targets are:

| Target | Objects |
|---|---|
| `all` | every object the operator creates for a `Cluster`, a `Pooler`, a `ScheduledBackup`, or a `Backup` |
| `allPods` | `pgPods`, `poolerPods`, and `majorUpgradePods` |
| `pgPods` | the PostgreSQL instance pods |
| `majorUpgradePods` | the pods of the major upgrade jobs |
| `poolerPods` | the pods of the poolers |
| `poolerDeployments` | the deployments of the poolers |
| `services` | the services of the clusters and of the poolers |
| `persistentVolumeClaims` | the data, WAL, and tablespace PVCs |
| `secrets` | the secrets the operator creates: credentials, CA and certificates, pull secrets, and the password and client certificate secrets of the `DatabaseRole`s |
| `podDisruptionBudgets` | the pod disruption budgets of the clusters |
| `backups` | the backups created by the scheduled backups |
| `volumeSnapshots` | the volume snapshots of the backups |

A rule applies to the objects of every resource, unless it names the kinds of
resources it applies to in `resources`: `Cluster`, `Pooler`,
`ScheduledBackup`, or `Backup`. For example, to give the services of the
clusters and those of the poolers different values, and a label to every
object of the poolers:

```yaml
  MANDATORY_METADATA: |
    - resources: [Cluster]
      targets: [services]
      labels:
        lb-pool: databases
    - resources: [Pooler]
      targets: [services]
      labels:
        lb-pool: poolers
    - resources: [Pooler]
      targets: [all]
      labels:
        component: pooler
```

Each target of a rule naming resources must reach the objects of each of
them:

| Resource | Targets |
|---|---|
| `Cluster` | `all`, `allPods`, `pgPods`, `majorUpgradePods`, `services`, `persistentVolumeClaims`, `secrets`, `podDisruptionBudgets` |
| `Pooler` | `all`, `allPods`, `poolerPods`, `poolerDeployments`, `services`, `secrets` |
| `ScheduledBackup` | `all`, `backups` |
| `Backup` | `all`, `volumeSnapshots` |

The backups are objects of the `ScheduledBackup` creating them, and the volume
snapshots objects of their `Backup`.

The copies of the default monitoring queries, a ConfigMap and a Secret shared
by the clusters of a namespace, and the Secrets the operator creates for the
`DatabaseRole`s, the generated password Secret and the client certificate
Secret, are objects of the `Cluster` for these settings: they get the rules
naming `Cluster` or no resource, but none of the metadata of a cluster. The
existing Secrets of the `DatabaseRole`s get a rule added later in place; on
a password Secret, this change makes the instance manager apply the same
password to the role once again.

When several rules give the same key to an object, the most specific target
wins, whatever the order of the rules: a kind of pod over `allPods`, `allPods`
or any other kind over `all`. Two rules giving the same key two values on the
same target of the same resource are an error.

:::warning
    A rule reaching the pods of the poolers (`all`, `allPods` or `poolerPods`)
    changes the pod template of every `Pooler` Deployment: adding, changing or
    removing such a rule in the operator configuration rolls out all the
    poolers the operator manages at the same time, when it restarts. The
    instance pods are patched in place, without a restart.
:::

On a given object, by increasing precedence:

1. `DEFAULT_METADATA`
2. the metadata set by the resource: `inheritedMetadata` and the cluster's own
   labels and annotations selected by `INHERITED_LABELS` and
   `INHERITED_ANNOTATIONS` for a cluster, with the service template of an
   additional managed Service below them, the pod and service templates for a
   pooler, the PVC and the volume snapshot settings of the cluster for a
   volume snapshot, then the `metadataPropagation` rules of the resource
3. `MANDATORY_METADATA`

The rules cannot target the labels and annotations the operator sets itself
(the `cnpg.io` domain and its subdomains, and the `app.kubernetes.io` labels it
fills), nor be used in selectors. The operator does not start when a setting is
not valid, and names the rule in its log. As for the inherited metadata,
removing a rule does not remove its keys from the existing objects.

## Current limitations

Currently, CloudNativePG doesn't automatically propagate labels or
annotations deletions. Therefore, when an annotation or label is removed from
a cluster that was previously propagated to the underlying pods, the operator
doesn't remove it on the associated resources.
