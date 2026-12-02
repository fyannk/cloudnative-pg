---
id: storage
sidebar_position: 280
title: Storage
---

# Storage
<!-- SPDX-License-Identifier: CC-BY-4.0 -->

Storage is the most critical component in a database workload.
Storage must always be available, scale, perform well,
and guarantee consistency and durability. The same expectations and
requirements that apply to traditional environments, such as virtual machines
and bare metal, are also valid in container contexts managed by Kubernetes.

:::info[Important]
    When it comes to dynamically provisioned storage,
    Kubernetes has its own specifics. These include *storage classes*, *persistent
    volumes*, and *Persistent Volume Claims (PVCs)*. You need to own these
    concepts, on top of all the valuable knowledge you've built over
    the years in terms of storage for database workloads on VMs and
    physical servers.
:::

There are two primary methods of access to storage:

- **Network** – Either directly or indirectly. (Think of an NFS volume locally
  mounted on a host running Kubernetes.)
- **Local** – Directly attached to the node where a pod is running. This also
  includes directly attached disks on bare metal installations of Kubernetes.

Network storage, which is the most common usage pattern in Kubernetes,
presents the same issues of throughput and latency that you can
experience in a traditional environment. These issues can be accentuated in
a shared environment, where I/O contention with several applications
increases the variability of performance results.

Local storage enables shared-nothing architectures, which is more suitable
for high transactional and very large database (VLDB) workloads, as it
guarantees higher and more predictable performance.

:::warning
    Before you deploy a PostgreSQL cluster with CloudNativePG,
    ensure that the storage you're using is recommended for database
    workloads. We recommend clearly setting performance expectations by
    first benchmarking the storage using tools such as [fio](https://fio.readthedocs.io/en/latest/fio_doc.html)
    and then the database using [pgbench](https://www.postgresql.org/docs/current/pgbench.html).
:::

:::info
    CloudNativePG doesn't use `StatefulSet` for managing data persistence.
    Rather, it manages PVCs directly. If you want
    to know more, see
    [Custom pod controller](controller.md).
:::

## Backup and recovery

Since CloudNativePG supports volume snapshots for both backup and recovery,
we recommend that you also consider this aspect when you choose your storage
solution, especially if you manage very large databases.

:::info[Important]
    See the Kubernetes documentation for a list of all
    the supported [container storage interface (CSI) drivers](https://kubernetes-csi.github.io/docs/drivers.html)
    that provide snapshot capabilities.
:::

## Benchmarking CloudNativePG

Before deploying the database in production, we recommend that you benchmark
CloudNativePG in a controlled Kubernetes environment. Follow the guidelines in
[Benchmarking](benchmarking.md).

Briefly, we recommend operating at two levels:

- Measuring the performance of the underlying storage using fio, with relevant
  metrics for database workloads such as throughput for sequential reads, sequential
  writes, random reads, and random writes
- Measuring the performance of the database using pgbench, the default benchmarking tool
  distributed with PostgreSQL

:::info[Important]
    You must measure both the storage and database performance before putting
    the database into production. These results are extremely valuable not just in
    the planning phase (for example, capacity planning). They are also valuable in
    the production lifecycle, particularly in emergency situations when you don't
    have time to run this kind of test. Databases change and evolve over time, and
    so does the distribution of data, potentially affecting performance. Knowing
    the theoretical maximum throughput of sequential reads or writes is extremely
    useful in those situations. This is true especially in shared-nothing contexts,
    where results don't vary due to the influence of external workloads.

    Know your system: benchmark it.
:::

## Encryption at rest

Encryption at rest is possible with CloudNativePG. The operator delegates that
to the underlying storage class. See the storage class for
information about this important security feature.

## Persistent Volume Claim (PVC)

The operator creates a PVC for each PostgreSQL instance, with the goal of
storing the `PGDATA`. It then mounts it into each pod.

Additionally, it supports creating clusters with:

- A separate PVC on which to store PostgreSQL WAL, as explained in
  [Volume for WAL](#volume-for-wal)
- Additional separate volumes reserved for PostgreSQL tablespaces, as explained
  in [Tablespaces](tablespaces.md)

In CloudNativePG, the volumes attached to a single PostgreSQL instance are
defined as a *PVC group*.

## Configuration via a storage class

:::info[Important]
    CloudNativePG was designed to work interchangeably with all storage classes.
    As usual, we recommend properly benchmarking the storage class in a
    controlled environment before deploying to production.
:::

The easiest way to configure the storage for a PostgreSQL class is to request
storage of a certain size, like in the following example:

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: postgresql-storage-class
spec:
  instances: 3
  storage:
    size: 1Gi
```

Using the previous configuration, the generated PVCs are satisfied by the
default storage class of the Kubernetes cluster, unless the operator
configuration sets one with `DEFAULT_STORAGE_CLASS` (see
[Operator configuration](operator_conf.md)): that class is then written into
the `storageClass` field of every storage section of the `Cluster` that does
not name one, when the `Cluster` is created. If the target Kubernetes cluster
has no default storage class, or even if you need your PVCs to be satisfied by
a known storage class, you can set it into the custom resource:

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: postgresql-storage-class
spec:
  instances: 3
  storage:
    storageClass: standard
    size: 1Gi
```

:::info
    `DEFAULT_STORAGE_CLASS` applies to new `Cluster` resources only. It is not
    written into a `Cluster` being created when PVCs labeled with its name
    (`cnpg.io/cluster`) already exist in its namespace. That happens when a
    `Cluster` object is created again over the volumes of a previous one with
    the same name, for example when the Kubernetes resources are restored from
    a backup, or when a GitOps tool deletes the `Cluster` and creates it again:
    the object comes back without its status, and the operator reuses the
    existing PVCs. Writing the class into such a `Cluster` would put its next
    volumes on a different storage class than its existing ones. Its storage
    sections are left as they are instead, so that new volumes are created as
    the existing ones were: with the class named in the `Cluster`, or with the
    default storage class of the Kubernetes cluster. Name the class in the
    `Cluster` definition you restore or synchronize to make that explicit.
    The PVCs being deleted do not count: after a `Cluster` is deleted, its
    PVCs stay in the `Terminating` state until its Pods are gone, and a
    `Cluster` created again with the same name in the meantime is a new one,
    which gets the default class.

    A storage section added to an existing `Cluster`, such as `walStorage`
    or a new tablespace, does not get `DEFAULT_STORAGE_CLASS` either: its
    PVCs get the default storage class of the Kubernetes cluster, and stay
    `Pending` when it has none. Name the class in the section you add.
:::

## Configuration via a PVC template

To further customize the generated PVCs, you can provide a PVC template inside the custom resource,
like in the following example:

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: postgresql-pvc-template
spec:
  instances: 3

  storage:
    pvcTemplate:
      accessModes:
        - ReadWriteOnce
      resources:
        requests:
          storage: 1Gi
      storageClassName: standard
      volumeMode: Filesystem
```

## Volume for WAL

By default, PostgreSQL stores all its data in the so-called `PGDATA` (a
directory). One of the core directories inside `PGDATA` is `pg_wal`, which
contains the log of transactional changes that occurred in the database, in the
form of segment files. (`pg_wal` is historically known as `pg_xlog` in
PostgreSQL.)

:::info
    Normally, each segment is 16MB in size, but you can configure the size
    using the `walSegmentSize` option. This option is applied at cluster
    initialization time, as described in
    [Bootstrap an empty cluster](bootstrap.md#bootstrap-an-empty-cluster-initdb).
:::

In most cases, having `pg_wal` on the same volume where `PGDATA`
resides is fine. However, having WALs stored in a separate
volume has a few benefits:

- **I/O performance** – By storing WAL files on different storage from `PGDATA`,
  PostgreSQL can exploit parallel I/O for WAL operations (normally
  sequential writes) and for data files (tables and indexes for example), thus
  improving vertical scalability.

- **More reliability** – By reserving dedicated disk space to WAL files, you
  can be sure that exhausting space on the `PGDATA` volume
  never interferes with WAL writing. This behavior ensures that your PostgreSQL primary
  is correctly shut down.

- **Finer control** – You can define the amount of space dedicated to both
  `PGDATA` and `pg_wal`, fine tune [WAL
  configuration](https://www.postgresql.org/docs/current/wal-configuration.html)
  and checkpoints, and even use a different storage class for cost optimization.

- **Better I/O monitoring** – You can constantly monitor the load and disk usage
  on both `PGDATA` and `pg_wal`. You can also set alerts that notify you in case,
  for example, `PGDATA` requires resizing.

:::note[Write-Ahead Log (WAL)]
    See [Reliability and the Write-Ahead Log](https://www.postgresql.org/docs/current/wal.html)
    in the PostgreSQL documentation for more information.
:::

You can add a separate volume for WAL using the `.spec.walStorage` option.
It follows the same rules described for the `storage` field and provisions a
dedicated PVC. For example:

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: separate-pgwal-volume
spec:
  instances: 3
  storage:
    size: 1Gi
  walStorage:
    size: 1Gi
```

:::info[Important]
    Removing `walStorage` isn't supported. Once added, a separate volume for
    WALs can't be removed from an existing Postgres cluster.
:::

## Volumes for tablespaces

CloudNativePG supports declarative tablespaces. You can add one or more
volumes, each dedicated to a single PostgreSQL tablespace.
See [Tablespaces](tablespaces.md) for details.

## Volume expansion

Kubernetes exposes an API allowing [expanding PVCs](https://kubernetes.io/docs/concepts/storage/persistent-volumes/#expanding-persistent-volumes-claims)
that's enabled by default. However, it needs to be supported by the underlying `StorageClass`.

To check if a certain `StorageClass` supports volume expansion, you can read the `allowVolumeExpansion`
field for your storage class:

```
$ kubectl get storageclass -o jsonpath='{$.allowVolumeExpansion}' premium-storage
true
```

A PVC not bound to a volume yet, such as the one of a replica whose Pod
cannot be scheduled, is resized once bound: the API server refuses to change
its request before.

### When the expansion is refused

The API server refuses to expand a PVC when its `StorageClass` does not allow
it, when a `ResourceQuota` on `requests.storage` is full, or when an admission
webhook denies the request. The operator then sets the
`VolumeExpansionRefused` condition of the `Cluster` to `True`, with a reason
telling which of the three it is (`StorageClassForbidsExpansion`,
`QuotaExceeded` or `Forbidden`), and a message naming the refused PVCs, the
size requested, the answer of the API server and the ways out. It records a
`Warning` event with the same reason and message when the condition appears or
its message changes:

```sh
kubectl get cluster cluster-example \
  -o jsonpath='{.status.conditions[?(@.type=="VolumeExpansionRefused")]}'
kubectl get events --field-selector involvedObject.name=cluster-example,type=Warning
```

A refused expansion does not stop the management of the `Cluster`: every PVC
is attempted, and the reconciliation goes on with the instances (scaling,
rolling updates, re-creation of a missing instance). The refused PVCs keep
their size, while the PVCs created from then on get the requested one. The
operator retries the expansion every minute, so a `StorageClass` or a quota
fixed in the meantime is picked up without any change to the `Cluster`.

The size of the `Cluster` storage cannot be lowered back below the size
already requested, so the ways out are:

- allow the expansion: set `allowVolumeExpansion: true` on the `StorageClass`,
  or raise the `ResourceQuota`;
- keep the existing volumes at their size: set `resizeInUseVolumes: false` in
  the storage section, as described in [Re-creating storage](#re-creating-storage).

Once every PVC accepts the requested size, or no longer needs to be resized,
the condition turns `False` with the `VolumeExpansionAccepted` reason, and a
`Normal` event says so. A `Cluster` that never had a refused expansion has no
such condition.

While a `Cluster` is hibernated the condition is not evaluated: it keeps its
last status and message until the `Cluster` is resumed.

:::note[Known issue]
    Any `403 Forbidden` answer to the patch of a PVC is reported as a refused
    expansion, including an RBAC error, such as a missing `patch` permission
    of the operator on `persistentvolumeclaims`. Such a case shows up with
    the `Forbidden` reason: read the answer of the API server quoted in the
    message of the condition before acting on the `StorageClass` or the
    quota.
:::

### Using the volume expansion Kubernetes feature

Given the storage class supports volume expansion, you can change the size
requirement of the `Cluster`, and the operator applies the change to every PVC.

If the `StorageClass` supports [online volume resizing](https://kubernetes.io/docs/concepts/storage/persistent-volumes/#resizing-an-in-use-persistentvolumeclaim),
the change is immediately applied to the pods. If the underlying storage class
doesn't support that, you must delete the pod to trigger the resize.

The best way to proceed is to delete one pod at a time, starting from replicas
and waiting for each pod to be back up.

The operator tells when this is needed: when the filesystem of a resized volume
still waits for its resize after two minutes, the `Cluster` gets the
`VolumeResizePending` condition and a `Warning` event naming the instances to
restart. The operator does not restart them itself. The condition turns
`False` once no volume waits anymore.

For a volume with [`autoGrow`](#growing-the-volumes-automatically), a PVC
created for a new or re-created instance gets the largest size among the
existing PVCs of its volume, when it is above the size of the `Cluster`: a
grown volume keeps that size on every instance. Without `autoGrow`, a new PVC
always gets the size of the `Cluster`.

### Growing the volumes automatically

The `autoGrow` stanza of a storage section grows its PVCs when their filesystem
is almost full, up to a maximum size, without changing the size in the
`Cluster`. It can be set in `storage`, in `walStorage` and in the `storage` of
each tablespace, and applies to the volumes of its own section:

```yaml
spec:
  storage:
    size: 10Gi
    autoGrow:
      maxSize: 100Gi
      threshold: 80
      step: 20%
```

- `maxSize` (required) is the size the PVCs are never grown beyond.
- `threshold` (default `80`, from `50` to `95`) is the percentage of the
  filesystem used, on any instance, above which the PVCs are grown.
- `step` (default `20%`) is how much the PVCs are grown at a time: a percentage
  of their current size, or a quantity such as `5Gi`.

The operator grows the volumes only when its `AUTOGROW_ENABLED` setting is
`true` (see [Operator configuration](operator_conf.md)). It is `false` by
default, as upstream has no `autoGrow`: a `Cluster` with an `autoGrow` section
is then accepted with an admission warning, no volume is grown, and new PVCs
are created at the size in the `Cluster`. When upgrading from a fork release
earlier than `1.30.2-5`, which grew the volumes without this setting, set it to
`true` before or with the upgrade, or the volumes stop growing. The volumes
already grown keep their size, and the PVCs of new instances are created at
the size in the `Cluster` until the setting is `true`.

Each instance reports the space used on each of its volumes in its status,
which the operator reads at least every 30 seconds. The operator grows a volume
only on one of these signals:

- **the usage reported while PostgreSQL is up**: the most used filesystem of
  the volume, among the instances, crosses the threshold;
- **an explicit full-disk stop**: the instance manager of an instance named
  the volume as full when exiting, as described below. The instance counts as fully used for that
  volume, once per stop: the PostgreSQL container stays terminated, then not
  ready, until the kubelet restarts it, which can take minutes in
  `CrashLoopBackOff`. The operator records the stop it grew the volume for, by
  the time the container finished, in the `cnpg.io/autoGrowLastTermination`
  annotation of the PVC of the instance, and grows the volume again only for a
  new stop. A stop while the volume is already being grown is attributed to
  that growth.

An instance that cannot report its usage for another reason, the instance
manager being unreachable for example, never grows a volume.

On a signal, the operator grows the PVCs of that volume on every instance
together, by one step, through the same path as a change of the size, and
records a `Normal` event `VolumeAutoGrow`. It grows them again only once every
PVC of the volume got the size of the previous step: a PVC whose expansion was
refused, by a quota or by its `StorageClass`, still requests its old size and
holds the next step back, so the other PVCs are not grown up to `maxSize` while
it stays behind. A PVC not bound to a volume yet, such as the PVC of a replica
being created whose Pod cannot be scheduled, holds nothing back: it is grown
once bound, as the size of a PVC cannot change before. Neither does the PVC of
an instance whose Pod does not run, its node being lost for example: its
filesystem is resized only once a Pod mounts it.

While an instance is not active, a Pod being created, `Pending` or
`Terminating` for example, the operator does not reconcile the PVCs of the
`Cluster`, as for a change of the size, and autoGrow waits with them. Two
cases do not wait: a volume still grows while a Job creates an instance, and
after an instance stops because its volume is full, as described below.

The size in the `Cluster` is never changed: the PVCs are the record of the
growth. A manifest kept in Git therefore stays in sync, and a `Cluster`
re-created from it keeps the size of its existing PVCs. Raising the size in the
`Cluster` above the grown size still works, and lowering it is still refused.

The operator does not grow a volume, and sets the `VolumeAutoGrowStopped`
condition of the `Cluster` to `True` with a `Warning` event, when the volume is
above its threshold and:

- it reached `maxSize` (reason `MaxSizeReached`);
- it holds the WAL files and the WAL archiving is failing (reason
  `WALArchivingFailing`): the WAL files that cannot be archived are kept, and
  growing the volume would only hide the failure until `maxSize`. Once
  PostgreSQL has stopped on the full volume, it archives nothing and the
  condition stays: raise the size in the `Cluster` to let it start again;
- the storage driver found the expansion of one of its PVCs infeasible, as
  reported by the `allocatedResourceStatuses` of the PVC (reason
  `VolumeExpansionInfeasible`): Kubernetes does not complete such an
  expansion, and the events of the PVC give its cause. Lowering the request of
  the PVC back, as Kubernetes allows to recover, is undone by the operator
  while the section has `autoGrow`: remove `autoGrow` from the section and set
  its `resizeInUseVolumes` to `false` first, then lower the request, and set
  them back once the storage can expand the volume.

The WAL archiving is failing when the `ContinuousArchiving` condition of the
`Cluster` is `False`. Only the instances set this condition, each time they
archive a WAL file, so a failure would stay reported once the archiving
configuration is removed, if no WAL file is archived again, for example while
PostgreSQL is stopped by the full disk. The operator therefore ignores the
condition, without changing it, for a `Cluster` that has no Barman object store
and no enabled plugin, or that disables the WAL archiving with the
`cnpg.io/skipWalArchiving` annotation: removing the archiving configuration
lets `autoGrow` grow the volume again.

The `VolumeAutoGrowStopped` condition turns `False` with the
`VolumeAutoGrowResumed` reason once no
volume is in these cases. A refused expansion is reported by the
`VolumeExpansionRefused` condition, described above, and the same step is
retried.

`autoGrow` requires `resizeInUseVolumes`, and a `StorageClass` allowing volume
expansion, preferably online. It reads the filesystem of the volume as the
instance sees it: with a provisioner backing the volumes with a directory of a
shared filesystem, such as `local-path` or NFS, that filesystem is not the one
of the PVC, and its usage does not grow the volume. A full-disk stop still does,
by one step at each stop and up to `maxSize`: an instance that is stopped
reports no filesystem to compare with the PVC, so do not enable `autoGrow` with
such a provisioner.

#### The full-disk stop of an instance

The instance manager exits with code `4` when the volume holding the WAL files
has no room left for a WAL segment, and names it in the termination message of
the PostgreSQL container, `/dev/termination-log`, which the kubelet reports in
`lastState.terminated.message` of the container status:

```json
{"reason":"DiskFull","volumes":["wal"]}
```

The volume is named `wal`, or `pgdata` without a WAL volume.

A full `PGDATA` or tablespace volume, with the WAL files on a separate volume,
does not stop PostgreSQL, and the usage reported by the instance grows it.
PostgreSQL may still fail to run on such a volume, typically a replica that
cannot replay, and its instance, restarting in a loop, reports no usage.
Whenever it exits, for any reason and with its usual exit code, the instance
manager therefore names the volumes with less than a PostgreSQL block (8kB)
available, or with no free inode, in the same message:

```json
{"reason":"DiskFull","volumes":["pgdata","tbs-alpha"]}
```

The volumes are named `pgdata`, `wal`, and `tbs-` followed by the name of the
tablespace.

An exit code `4` without such a message, written by an instance manager older
than this feature, stands for the volume holding the WAL files. With the exit
code `4` only, the operator does not fail over to another instance, as
described in ["Disk Full Failure"](instance_manager.md#disk-full-failure).

#### Known limitations

- A resize that stalls in the storage backend leaves `autoGrow` waiting, with
  no condition on the `Cluster`: the PVC keeps requesting more than its
  capacity, and no step is taken until it gets it. A resize waiting for a
  restart of the Pod is reported by the `VolumeResizePending` condition. Some backends limit the
  number of modifications of a volume, such as AWS EBS, which accepts one
  modification every six hours.
- An instance manager older than `autoGrow` reports no usage of its volumes:
  the usage of its instance is ignored, and only a full WAL volume stopping its
  PostgreSQL counts. `autoGrow` is fully active once every instance manager is
  upgraded.
- Turning `autoGrow` off after it grew a volume leaves the PVCs larger than the
  size in the `Cluster`: the operator logs `cannot decrease storage
  requirement` at each reconciliation, and the PVC of a new instance gets the
  size in the `Cluster`, which may be too small for the data. Set the size in
  the `Cluster` to the grown size before removing `autoGrow`.
- [Reducing a volume](#volume-reduction) requires removing its `autoGrow`
  stanza first: with `autoGrow`, a re-created instance gets the size of the
  other instances, not the smaller size in the `Cluster`.
- `autoGrow` keeps growing the volumes while a replica is being created. It
  does not while the `Cluster` is hibernated, while a switchover or a failover
  is in progress, or while the primary does not report its status: it resumes
  with the next complete reconciliation.
- A new `Cluster` restored from a `VolumeSnapshot` of a grown volume, with a
  smaller size in its specification, fails to create its PVCs: a PVC cannot be
  smaller than the snapshot it is restored from. Give the new `Cluster` at least
  the grown size.
- When the expansion of a step is refused to some PVCs of a volume, no
  `VolumeAutoGrow` event is recorded for that volume, even for the PVCs that
  accepted it: the `VolumeExpansionRefused` condition reports the refusal.
- Outside of the volume holding the WAL files, a stop of PostgreSQL names only
  the volumes with less than a PostgreSQL block (8kB) available, or with no
  free inode: a write failing on a volume with more room left is not named,
  and grows no volume until the usage reported by the instance reaches the
  threshold.

### Re-creating storage

If the storage class doesn't support volume expansion, you can still regenerate
your cluster on different PVCs. Allocate new PVCs with increased storage and
then move the database there. This operation is feasible only when the cluster
contains more than one node.

While you do that, you need to prevent the operator from changing the existing
PVC by disabling the `resizeInUseVolumes` flag, like in the following example:

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: postgresql-pvc-template
spec:
  instances: 3

  storage:
    storageClass: standard
    size: 1Gi
    resizeInUseVolumes: False
```

To move the entire cluster to a different storage area, you need to re-create
all the PVCs and all the pods. Suppose you have a cluster with three replicas,
like in the following example:

```
$ kubectl get pods
NAME                READY   STATUS    RESTARTS   AGE
cluster-example-1   1/1     Running   0          2m37s
cluster-example-2   1/1     Running   0          2m22s
cluster-example-3   1/1     Running   0          2m10s
```

To re-create the cluster using different PVCs, you can edit the cluster
definition to disable `resizeInUseVolumes`. Then re-create every instance in a
different PVC.

For example, re-create the storage for `cluster-example-3`:

```
$ kubectl delete pvc/cluster-example-3 pod/cluster-example-3
```

:::info[Important]
    If you created a dedicated WAL volume, both PVCs must be deleted during
    this process. The same procedure applies if you want to regenerate the WAL
    volume PVC. You can do this by also disabling `resizeInUseVolumes` for the
    `.spec.walStorage` section.
:::

:::note
    A volume is resized when the `resizeInUseVolumes` of its own section
    allows it (`.spec.walStorage` for the WAL volumes, the `storage` of each
    tablespace for its volumes) and the one of `.spec.storage` allows it too:
    `resizeInUseVolumes: false` in `.spec.storage` prevents the resize of
    every volume. A section with [`autoGrow`](#growing-the-volumes-automatically)
    follows its own flag only.
    As upstream, a change of `volumeAttributesClassName` is applied only when
    `.spec.storage.pvcTemplate` is set, whatever the `resizeInUseVolumes` flags say.
    The operator then applies to each volume the class in the `pvcTemplate` of
    its own section.
:::

:::note
    In upstream releases, only the flag of `.spec.storage` counts, for every
    volume, and the flags of `.spec.walStorage` and of the tablespaces are
    ignored. Here they can also prevent the resize of their own volumes.
:::

For example, if a PVC dedicated to WAL storage is present:

```
$ kubectl delete pvc/cluster-example-3 pvc/cluster-example-3-wal pod/cluster-example-3
```

Having done that, the operator orchestrates creating another replica with a
resized PVC:

```
$ kubectl get pods
NAME                           READY   STATUS      RESTARTS   AGE
cluster-example-1              1/1     Running     0          5m58s
cluster-example-2              1/1     Running     0          5m43s
cluster-example-3-join-v2      0/1     Completed   0          17s
cluster-example-3              1/1     Running     0          10s
```

## Volume reduction

Kubernetes does not provide an API to shrink a PVC, and CloudNativePG's
validating webhook rejects any attempt to decrease `.spec.storage.size`,
`.spec.walStorage.size` or any tablespace storage size in `.spec.tablespaces`.
You can still reduce the storage of a cluster, but only by recreating
each instance with a smaller volume, as described below.

:::warning
CloudNativePG does not support automated volume shrinking, as it is a
delicate operation that can lead to data loss if performed incorrectly. For
the time being, it can only be achieved manually, through the supervised
procedure described below.
This procedure requires you to temporarily disable the validating webhook.
While validation is disabled, the operator accepts spec changes that would
normally be rejected, including unsafe or destructive ones. Proceed with
caution and at your own risk, and re-enable validation as soon as possible.

Before you start, make sure the cluster's current data, WAL, and any tablespace
data comfortably fit within the new, smaller sizes. If they don't, the instances
recreated on smaller volumes can fail to rejoin or quickly run out of space.
:::

To reduce the size of the persistent volumes:

1. Disable the validating webhook by setting the `cnpg.io/validation: disabled`
   annotation on the `Cluster`, set `.spec.storage.size` (and, if present,
   `.spec.walStorage.size` or tablespace storage size in `.spec.tablespaces`)
   to the new, smaller value, and increase `.spec.instances` by 1 to provide a
   spare instance during the rollout.
2. Re-enable validation by removing the `cnpg.io/validation` annotation (or
   setting it to `enabled`). The new, smaller size is now stored in the spec
   and is applied to every instance the operator recreates from this point on.
   Existing instances keep their current volumes; for each one, the operator
   logs an informational `cannot decrease storage requirement` message until
   that instance is recreated. This is expected and harmless.
3. Destroy one standby that still has a volume of the old size. The operator
   provisions a replacement instance — reusing the name of the one you
   destroyed, since instance serials are recycled — on the new, smaller volume:

   ```sh
   kubectl-cnpg destroy CLUSTER INSTANCE
   ```

4. Wait for the operator to create the replacement instance and for it to
   become healthy.
5. Repeat steps 3 and 4 for every remaining standby that still has an
   old-size volume.
6. Promote one of the newly created standbys so that the current primary —
   which still has an old-size volume — is demoted to a standby:

   ```sh
   kubectl-cnpg promote CLUSTER INSTANCE
   ```

7. Destroy the former primary (now a standby with an old-size volume) so the
   operator provisions its replacement on the new, smaller volume, and wait
   until all instances are healthy.
8. Decrease `.spec.instances` back to its original value.

## Static provisioning of persistent volumes

CloudNativePG was designed to work with dynamic volume provisioning. This
capability allows storage volumes to be created on demand when requested by
users by way of storage classes and PVC templates.
See [Re-creating storage](#re-creating-storage).

However, in some cases, Kubernetes administrators prefer to manually create
storage volumes and then create the related `PersistentVolume` objects for
their representation inside the Kubernetes cluster. This is also known as
*pre-provisioning* of volumes.

:::info[Important]
    We recommend that you avoid pre-provisioning volumes, as it has an effect
    on the high availability and self-healing capabilities of the operator. It
    breaks the fully declarative model on which CloudNativePG was built.
:::

To use a pre-provisioned volume in CloudNativePG:

1. Manually create the volume outside Kubernetes.
2. Create the `PersistentVolume` object to match this volume using the
   correct parameters as required by the actual CSI driver (that is, `volumeHandle`,
   `fsType`, `storageClassName`, and so on).
3. Create the Postgres `Cluster` using, for each storage section, a coherent
   [`pvcTemplate`](storage.md#configuration-via-a-pvc-template)
   section that can help Kubernetes match the `PersistentVolume`
   and enable CloudNativePG to create the needed `PersistentVolumeClaim`.

:::warning
    With static provisioning, it's your responsibility to ensure that Postgres
    pods can be correctly scheduled by Kubernetes where a pre-provisioned volume
    exists. (The scheduling configuration is based on the affinity rules of your
    cluster.) Make sure you check for any pods stuck in `Pending` after you deploy
    the cluster. If the condition persists, investigate why it's happening.
:::

## Block storage considerations (Ceph/Longhorn)

Most block storage solutions in Kubernetes, such as Longhorn and Ceph,
recommend having multiple replicas of a volume to enhance resiliency. This
approach works well for workloads that lack built-in resiliency.

However, CloudNativePG integrates this resiliency directly into the Postgres
`Cluster` through the number of instances and the persistent volumes attached
to them, as explained in ["Synchronizing the state"](architecture.md#synchronizing-the-state).

As a result, defining additional replicas at the storage level can lead to
write amplification, unnecessarily increasing disk I/O and space usage.

For CloudNativePG usage, consider reducing the number of replicas at the block storage
level to one, while ensuring that no single point of failure (SPoF) exists at
the storage level for the entire `Cluster` resource. This typically means
ensuring that a single storage host—and ultimately, a physical disk—does not
host blocks from different instances of the same `Cluster`, in alignment with
the broader *shared-nothing architecture* principle.

In Longhorn, you can mitigate this risk by enabling strict-local data locality
when creating a custom storage class. Detailed instructions for creating a
volume with strict-local data locality are available [here](https://longhorn.io/docs/1.7.0/high-availability/data-locality/).
This setting ensures that a pod’s data volume resides on the same node as the
pod itself.

Additionally, your Postgres `Cluster` should have [pod anti-affinity rules](scheduling.md#isolating-postgresql-workloads)
in place to ensure that the operator deploys pods across different nodes,
allowing Longhorn to place the data volumes on the corresponding hosts. If
needed, you can manually relocate volumes in Longhorn by temporarily setting
the volume replica count to 2, reducing it afterward, and then removing the old
replica. If a host becomes corrupted, you can use the [`cnpg` plugin to destroy](kubectl-plugin.md#destroy)
the affected instance. CloudNativePG will then recreate the instance on another
host and replicate the data.

In Ceph, this can be configured through CRUSH rules. The documentation for
configuring CRUSH rules is available
[here](https://rook.io/docs/rook/latest-release/CRDs/Cluster/external-cluster/topology-for-external-mode/?h=topology).
These rules aim to ensure one volume per pod per node. You can also relocate
volumes by importing them into a different pool.
