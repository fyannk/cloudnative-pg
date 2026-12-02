---
id: operator_conf
sidebar_position: 260
title: Operator configuration
---

# Operator configuration
<!-- SPDX-License-Identifier: CC-BY-4.0 -->

The operator for CloudNativePG is installed from a standard
deployment manifest and follows the convention over configuration paradigm.
While this is fine in most cases, there are some scenarios where you want
to change the default behavior, such as:

- defining annotations and labels to be inherited by all resources created
  by the operator and that are set in the cluster resource
- defining a different default image for PostgreSQL or an additional pull secret

By default, the operator is installed in the `cnpg-system`
namespace as a Kubernetes `Deployment` called `cnpg-controller-manager`.

:::note
    In the examples below we assume the default name and namespace for the operator deployment.
:::

The behavior of the operator can be customized through a `ConfigMap`/`Secret` that
is located in the same namespace of the operator deployment and with
`cnpg-controller-manager-config` as the name.

:::info[Important]
    Any change to the config's `ConfigMap`/`Secret` will not be automatically
    detected by the operator, - and as such, it needs to be reloaded (see below).
    Moreover, changes only apply to the resources created after the configuration
    is reloaded.
:::

:::info[Important]
    The operator first processes the ConfigMap values and then the Secret’s, in this order.
    As a result, if a parameter is defined in both places, the one in the Secret will be used.
:::

## Available options

The operator looks for the following environment variables to be defined in the `ConfigMap`/`Secret`:

Name | Description
---- | -----------
`CERTIFICATE_DURATION` | Determines the lifetime of the generated certificates in days. Default is 90.
`CLUSTERS_ROLLOUT_DELAY` | The duration (in seconds) to wait between the roll-outs of different clusters during an operator upgrade. This setting controls the timing of upgrades across clusters, spreading them out to reduce system impact. The default value is `0` which means no delay between PostgreSQL cluster upgrades.
`CREATE_ANY_SERVICE` | When set to `true`, will create `-any` service for the cluster. Default is `false`
`DRAIN_TAINTS` | Specifies the taint keys that should be interpreted as indicators of node drain. By default, it includes the taints commonly applied by [kubectl](https://kubernetes.io/docs/concepts/scheduling-eviction/taint-and-toleration/), [Cluster Autoscaler](https://github.com/kubernetes/autoscaler), and [Karpenter](https://github.com/aws/karpenter-provider-aws): `node.kubernetes.io/unschedulable`, `ToBeDeletedByClusterAutoscaler`, `karpenter.sh/disrupted`, `karpenter.sh/disruption`.
`ENABLE_INSTANCE_MANAGER_INPLACE_UPDATES` | When set to `true`, enables in-place updates of the instance manager after an update of the operator, avoiding rolling updates of the cluster (default `false`)
`ENABLE_WEBHOOK_NAMESPACE_SUFFIX` | When set to `true`, the operator looks up its `MutatingWebhookConfiguration` and `ValidatingWebhookConfiguration` under names suffixed with `-<OPERATOR_NAMESPACE>` (e.g. `cnpg-mutating-webhook-configuration-cnpg-team-a` and `cnpg-validating-webhook-configuration-cnpg-team-a`). Use this when running multiple namespaced operator instances on the same cluster to avoid name collisions. The operator does not create the suffixed configurations; you must create them before starting the operator with this flag enabled. If `OPERATOR_NAMESPACE` is not set when this flag is enabled, the operator will refuse to start. Default is `false`.
`EXPIRING_CHECK_THRESHOLD` | Determines the threshold, in days, for identifying a certificate as expiring. Default is 7.
`INCLUDE_PLUGINS` | A comma-separated list of plugins to be always included in the Cluster's reconciliation.
`INHERITED_ANNOTATIONS` | List of annotation names that, when defined in a `Cluster` metadata, will be inherited by all the generated resources, including pods
`INHERITED_LABELS` | List of label names that, when defined in a `Cluster` metadata, will be inherited by all the generated resources, including pods
`INSTANCES_ROLLOUT_DELAY` | The duration (in seconds) to wait between roll-outs of individual PostgreSQL instances within the same cluster during an operator upgrade. The default value is `0`, meaning no delay between upgrades of instances in the same PostgreSQL cluster.
`KUBERNETES_CLUSTER_DOMAIN` | Defines the domain suffix for service FQDNs within the Kubernetes cluster. If left unset, it defaults to "cluster.local".
`MANAGE_WEBHOOK_CONFIGURATIONS` | When set to `true` (default), the operator injects its CA bundle into the `MutatingWebhookConfiguration` and `ValidatingWebhookConfiguration`. Set to `false` when the CA bundle is injected externally, for example by cert-manager's CA injector or by GitOps. This is independent of the webhook serving certificate, which the operator always manages when it owns its PKI.
`METRICS_CERT_DIR` | The directory where TLS certificates for the operator metrics server are stored. When set, enables TLS for the metrics endpoint on port 8080. The directory must contain `tls.crt` and `tls.key` files following standard Kubernetes TLS secret conventions. If not set, the metrics server operates without TLS (default behavior).
`MONITORING_QUERIES_CONFIGMAP` | The name of a ConfigMap in the operator's namespace with a set of default queries (to be specified under the key `queries`) to be applied to all created Clusters
`MONITORING_QUERIES_SECRET` | The name of a Secret in the operator's namespace with a set of default queries (to be specified under the key `queries`) to be applied to all created Clusters
`OPERATOR_IMAGE_NAME` | The name of the operator image used to bootstrap Pods. Defaults to the image specified during installation.
`PGBOUNCER_IMAGE_NAME` | The name of the PgBouncer image used by default for new poolers. Defaults to the version specified in the operator.
`POSTGRES_IMAGE_NAME` | The name of the PostgreSQL image used by default for new clusters. Defaults to the version specified in the operator.
`PROPAGATE_PROXY_ENV` | When set to `true` (default), the proxy settings of the operator (`HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY`, read from its environment) are set on the PostgreSQL instances, bootstrap included, on the major upgrade jobs and on the PgBouncer poolers, unless the `Cluster` or the `Pooler` defines any of them. Set to `false` to keep the proxy settings to the operator. See [Proxy settings](#proxy-settings).
`PULL_SECRET_NAME` | Name of an additional pull secret to be defined in the operator's namespace and to be used to download images
`STANDBY_TCP_USER_TIMEOUT` | Defines the [`TCP_USER_TIMEOUT` socket option](https://www.postgresql.org/docs/current/runtime-config-connection.html#GUC-TCP-USER-TIMEOUT) in milliseconds for replication connections from standby instances to the primary. Default is 5000 (5 seconds). Set to `0` to use the system's default.
`WATCH_NAMESPACE` | Specifies the namespace(s) where the operator should watch for resources. Multiple namespaces can be specified separated by commas. If not set, the operator watches all namespaces (cluster-wide mode).

:::warning
    CloudNativePG does NOT currently support running multiple operators on
    the same cluster. While this can be achieved through the use of namespaced
    deployments using `ENABLE_WEBHOOK_NAMESPACE_SUFFIX` and `WATCH_NAMESPACE`,
    multiple operators still use the same set of shared CRDs. We cannot
    guarantee a backwards compatible upgrade across multiple concurrently
    running operators.
:::

Values in `INHERITED_ANNOTATIONS` and `INHERITED_LABELS` support path-like wildcards. For example, the value `example.com/*` will match
both the value `example.com/one` and `example.com/two`.

When you specify an additional pull secret name using the `PULL_SECRET_NAME` parameter,
the operator will use that secret to create a pull secret for every created PostgreSQL
cluster. That secret will be named `<cluster-name>-pull`.

The namespace where the operator looks for the `PULL_SECRET_NAME` secret is where
you installed the operator. If the operator is not able to find that secret, it
will ignore the configuration parameter.

## Proxy settings

Behind an egress proxy, the PostgreSQL instances need `HTTP_PROXY`,
`HTTPS_PROXY` and `NO_PROXY` for the traffic that leaves the Kubernetes
cluster, such as WAL archiving and backups to an object store. The operator
usually has these variables already: on OpenShift, Operator Lifecycle Manager
injects the cluster-wide proxy into the operator deployment, and on other
platforms they are set on the operator deployment.

By default (`PROPAGATE_PROXY_ENV` set to `true`), the operator copies its own
proxy settings to the environment of the instance pods, including the init
container that bootstraps them (initdb, join or recovery), to the major
upgrade jobs, and to the `pgbouncer` container of the poolers. Set it to
`false` to keep the proxy settings to the operator.

Propagation is on by default because an operator running behind a proxy is
expected to make the workloads it creates proxy-aware as well, as other
operators do, which is a requirement for operators certified on OpenShift.
The consequences on an existing installation are described below.

- The three variables are read from the environment of the operator, the
  upper case name first and the lower case one as a fallback, as Go does.
  Empty values are not propagated.
- Each setting is written in both spellings (`HTTP_PROXY` and `http_proxy`,
  and so on): Go reads the upper case name first, while curl and some Python
  tooling read the lower case one only.
- When the `env` stanza of a `Cluster`, or the `pgbouncer` container of a
  `Pooler` template, defines any of the six names, in any case, none of the
  operator settings is injected: the resource is in control of its proxy
  settings as a whole, including no proxy at all (an empty value) or a proxy
  URL with credentials read from a Secret through `valueFrom.secretKeyRef`.
  The `envFrom` stanza is not inspected: Kubernetes gives `env` precedence
  over `envFrom` on duplicate names, so an override that comes from a
  ConfigMap or a Secret needs an `env` entry as well.
- The propagated variables are part of the environment of the pods, so a
  change of the operator proxy rolls the clusters and poolers that receive
  them, as a change of `spec.env` or of the pooler template would. The
  `cnpg.io/reconcilePodSpec: disabled` annotation prevents the rollout as
  usual.
- On an operator that already runs behind a proxy, the first start of a
  version with this setting, such as an upgrade from an upstream release,
  adds them to every cluster and pooler. The rollout that any operator upgrade
  starts brings them, unless that upgrade would have kept the pods, with
  [in-place updates](installation_upgrade.md#in-place-updates-of-the-instance-manager):
  every instance is then restarted. Set `PROPAGATE_PROXY_ENV` to `false`
  before the upgrade to keep the pods without them; it does not prevent the
  rollout of the upgrade itself.
- A workload that reached an object store directly goes through the proxy once
  it has the variables, unless `NO_PROXY` matches the name of the object store:
  check it before the upgrade.
- A downgrade to a version without this setting, such as an upstream
  release, removes the propagated variables from the pods, which rolls every
  cluster and pooler that received them once more.

Keep in mind:

- `NO_PROXY` must cover the Kubernetes API server and the in-cluster traffic
  (service and pod networks, `.svc`, `.cluster.local`), otherwise the instance
  manager reaches the API server through the proxy. The propagated settings
  are the ones the operator itself runs with.
- A proxy URL with credentials is copied in clear text into the pod
  specification, even when the operator deployment reads it from a Secret
  through `valueFrom.secretKeyRef`: the operator propagates the resolved
  value. Use the `spec.env` override with a Secret for those clusters.
- The sidecars that a CNPG-I plugin adds to the instance pods by copying the
  environment of the `postgres` container, such as the one of the Barman Cloud
  plugin, get the propagated settings too, over the ones the plugin
  configuration gives: override them in `spec.env` of the `Cluster`.

:::warning
    Go honors the CIDR entries of `NO_PROXY`, such as `10.0.0.0/8`, but the
    Python tooling of the instances, such as `barman-cloud` and the `boto3`
    library it uses for S3, ignores them and matches host names only. An
    object store running inside the Kubernetes cluster, such as MinIO or
    another S3-compatible service reached through a `.svc` or
    `.cluster.local` name, must therefore be covered by a host name or a
    domain suffix in `NO_PROXY` (for example `.svc,.cluster.local`): a CIDR
    entry alone lets WAL archiving and backups go through the proxy, where
    they usually fail.
:::

:::warning
    The credentials of a proxy URL, such as
    `http://user:password@proxy:3128`, are copied as plain values into the
    environment of the instance and Pooler pods, where anyone allowed to read
    those pods can see them. Administrators who don't want that override the
    proxy settings, as for any proxy-aware operator: per resource, through
    `spec.env` of the `Cluster` or the `pgbouncer` container of the `Pooler`
    template with a `valueFrom.secretKeyRef`, or for the whole installation
    by setting `PROPAGATE_PROXY_ENV` to `false`.
:::
- At startup, the operator logs the names of the settings it propagates, not
  their values, and warns when a value is not a valid URL.

## Defining an operator config map

The example below customizes the behavior of the operator, by defining
the label/annotation names to be inherited by the resources created by
any `Cluster` object that is deployed at a later time, by enabling
[in-place updates for the instance
manager](installation_upgrade.md#in-place-updates-of-the-instance-manager),
and by spreading upgrades.

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: cnpg-controller-manager-config
  namespace: cnpg-system
data:
  CLUSTERS_ROLLOUT_DELAY: '60'
  ENABLE_INSTANCE_MANAGER_INPLACE_UPDATES: 'true'
  INHERITED_ANNOTATIONS: categories
  INHERITED_LABELS: environment, workload, app
  INSTANCES_ROLLOUT_DELAY: '10'
```

## Defining an operator secret

The example below customizes the behavior of the operator, by defining
the label/annotation names to be inherited by the resources created by
any `Cluster` object that is deployed at a later time, and by enabling
[in-place updates for the instance
manager](installation_upgrade.md#in-place-updates-of-the-instance-manager),
and by spreading upgrades.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: cnpg-controller-manager-config
  namespace: cnpg-system
type: Opaque
stringData:
  CLUSTERS_ROLLOUT_DELAY: '60'
  ENABLE_INSTANCE_MANAGER_INPLACE_UPDATES: 'true'
  INHERITED_ANNOTATIONS: categories
  INHERITED_LABELS: environment, workload, app
  INSTANCES_ROLLOUT_DELAY: '10'
```

## Restarting the operator to reload configs

For the change to be effective, you need to recreate the operator pods to
reload the config map. If you have installed the operator on Kubernetes
using the manifest you can do that by issuing:

```shell
kubectl rollout restart deployment \
    -n cnpg-system \
    cnpg-controller-manager
```

In general, given a specific namespace, you can delete the operator pods with
the following command:

```shell
kubectl delete pods -n [NAMESPACE_NAME_HERE] \
  -l app.kubernetes.io/name=cloudnative-pg
```

:::warning
    Customizations will be applied only to `Cluster` resources created
    after the reload of the operator deployment.
:::

Following the above example, if the `Cluster` definition contains a `categories`
annotation and any of the `environment`, `workload`, or `app` labels, these will
be inherited by all the resources generated by the deployment.

## Defaulting and validation without admission webhooks

CloudNativePG normally defaults and validates its resources through admission
webhooks. When the webhooks are not installed, or are temporarily unable to
respond, the operator performs the same defaulting and validation during
reconciliation as a fallback.

If a resource fails validation, reconciliation stops and the reason is surfaced
on the resource status: `Cluster` and `Backup` move to the `Invalid cluster
definition` and `invalid backup definition` phases respectively, while `Pooler`
and `ScheduledBackup` report it in `.status.error`. The status lists only the
offending field paths; the full validation error, which may contain field
values, is written to the operator logs only. Correcting the spec clears the
error and resumes reconciliation.

Validation performed during reconciliation honors the `cnpg.io/validation:
disabled` annotation, exactly as the admission webhook does.

## Profiling tools

The operator can expose a pprof HTTP server on `localhost:6060`.
To enable it, edit the operator deployment and add the flag
`--pprof-server=true` to the container args:

```shell
kubectl edit deployment -n cnpg-system cnpg-controller-manager
```

Add `--pprof-server=true` to the args list, for example:

```yaml
      containers:
      - args:
        - controller
        - --leader-elect
        - --config-map-name=cnpg-controller-manager-config
        - --secret-name=cnpg-controller-manager-config
        - --log-level=info
        - --pprof-server=true # relevant line
        command:
        - /manager
```

After saving, the deployment will roll out and the new pod will
have the pprof server enabled.

:::info[Important]
    The pprof server only serves plain HTTP on port `6060`.
:::

To access the pprof endpoints from your local machine, use
port-forwarding:

```shell
kubectl port-forward -n cnpg-system deploy/cnpg-controller-manager 6060
curl -sS http://localhost:6060/debug/pprof/
go tool pprof http://localhost:6060/debug/pprof/profile?seconds=30
```

You can also access pprof using the browser at [http://localhost:6060/debug/pprof/](http://localhost:6060/debug/pprof/).

:::warning
    The example above uses `kubectl port-forward` for local testing only.
    This is **not** the intended way to expose the feature in production.
    Treat pprof as a sensitive debugging interface and never expose it publicly.
    If you must access it remotely, secure it with proper network policies and access controls.
:::
