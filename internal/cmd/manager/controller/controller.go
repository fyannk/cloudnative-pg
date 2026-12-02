/*
Copyright © contributors to CloudNativePG, established as
CloudNativePG a Series of LF Projects, LLC.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

SPDX-License-Identifier: Apache-2.0
*/

// Package controller implement the command used to start the operator
package controller

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"os"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/cloudnative-pg/machinery/pkg/log"
	volumesnapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrs "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/discovery"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	apiv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/internal/cnpi/plugin/repository"
	"github.com/cloudnative-pg/cloudnative-pg/internal/configuration"
	"github.com/cloudnative-pg/cloudnative-pg/internal/controller"
	schemeBuilder "github.com/cloudnative-pg/cloudnative-pg/internal/scheme"
	webhookv1 "github.com/cloudnative-pg/cloudnative-pg/internal/webhook/v1"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/certs"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/filteredcache"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/multicache"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/operatormetrics"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/specs"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/versions"
)

var (
	scheme   = schemeBuilder.BuildWithAllKnownScheme()
	setupLog = log.WithName("setup")
)

const (
	// WebhookSecretName is the default name of the Secret holding the webhook certificate.
	WebhookSecretName = configuration.DefaultWebhookSecretName

	// WebhookServiceName is the default Service exposing the webhook server.
	WebhookServiceName = configuration.DefaultWebhookServiceName

	// LeaderElectionID is the default operator Leader Election ID
	LeaderElectionID = configuration.DefaultLeaderElectionID

	// CaSecretName is the default name of the Secret hosting the operator CA.
	CaSecretName = configuration.DefaultCaSecretName

	operatorDeploymentLabelSelector = "app.kubernetes.io/name=cloudnative-pg"

	// operatorClientCertCommonName is the fallback CN for the operator's in-memory
	// client certificate when the Pod hostname cannot be determined.
	operatorClientCertCommonName = "cloudnative-pg-operator"

	// helmReleaseSecretType is the Secret type Helm uses to store release
	// manifests (one revision per Secret).
	helmReleaseSecretType corev1.SecretType = "helm.sh/release.v1"
)

// leaderElectionConfiguration contains the leader parameters that will be passed to controllerruntime.Options.
type leaderElectionConfiguration struct {
	enable        bool
	leaseDuration time.Duration
	renewDeadline time.Duration
}

// cacheOptions returns the options of the manager cache: which objects of
// each kind are listed and watched, and what is stripped from them before
// they are stored. They apply to the cluster-wide cache and to the
// per-namespace caches alike.
func cacheOptions(conf *configuration.Data) cache.Options {
	cacheFilters := map[client.Object]cache.ByObject{
		// Helm stores each release revision as a Secret containing the full
		// (compressed, base64-encoded) manifest. These can be large, and
		// CNPG has no use for them, but the default cache would otherwise
		// list, watch, and store every one of them in every watched
		// namespace. Excluding them at the informer level, rather than via
		// a controller predicate, means they never get listed/watched/stored
		// at all.
		&corev1.Secret{}: {
			Field: fields.OneTermNotEqualSelector("type", string(helmReleaseSecretType)),
		},
	}

	// EndpointSlices are watched only to detect CNPG-i plugin rollouts, and
	// plugins are deployed in the operator namespace. Restricting the informer
	// to that namespace avoids listing and watching every EndpointSlice in the
	// cluster (one or more per Service in every namespace), which would
	// otherwise be cached just to be dropped by the controller predicate.
	//
	// The restriction is only applied when the operator namespace is known: an
	// empty namespace key is interpreted by controller-runtime as "all
	// namespaces", which would silently widen the cache instead of narrowing
	// it. When the namespace is unknown (e.g. local development outside a
	// Pod, without OPERATOR_NAMESPACE) the EndpointSlices are not watched.
	if conf.OperatorNamespace != "" {
		cacheFilters[&discoveryv1.EndpointSlice{}] = cache.ByObject{
			Namespaces: map[string]cache.Config{
				conf.OperatorNamespace: {},
			},
		}
	} else {
		setupLog.Info("Plugin EndpointSlice watch disabled: the operator namespace is unknown")
	}

	return cache.Options{
		ByObject: cacheFilters,
		// The operator never reads metadata.managedFields, and they are often
		// the largest part of a cached object's metadata: drop them before
		// the object is stored.
		DefaultTransform: cache.TransformStripManagedFields(),
	}
}

// RunController is the main procedure of the operator, and is used as the
// controller-manager of the operator and as the controller of a certain
// PostgreSQL instance.
//
// This code really belongs to app/controller_manager.go but we can't put
// it here to respect the project layout created by kubebuilder.
func RunController(
	metricsAddr string,
	configMapName string,
	secretName string,
	leaderConfig leaderElectionConfiguration,
	pprofDebug bool,
	port int,
	maxConcurrentReconciles int,
	conf *configuration.Data,
) error {
	ctx := context.Background()
	setupLog.Info("Starting CloudNativePG Operator",
		"version", versions.Version,
		"build", versions.Info)

	logOperatorNamespace(conf.DiscoverOperatorNamespace(configuration.ServiceAccountNamespaceFile), conf)

	if err := validateOperatorIdentity(conf); err != nil {
		setupLog.Error(err, "invalid operator identity")
		return err
	}

	// kubeClient is the Kubernetes client used during the initialization of
	// the operator, before the manager and its cache exist
	kubeClient, err := client.New(ctrl.GetConfigOrDie(), client.Options{Scheme: scheme})
	if err != nil {
		setupLog.Error(err, "unable to create Kubernetes client")
		return err
	}

	// The configuration is loaded before the manager is built, so that the
	// settings read from the operator ConfigMap and Secret apply to the
	// cache, to the watches and to the probes of the optional APIs
	settingsFromSecret, err := loadConfiguration(ctx, kubeClient, configMapName, secretName, conf)
	if err != nil {
		return err
	}
	if err := checkLoadedConfiguration(conf); err != nil {
		return err
	}

	discoveryClient, err := utils.GetDiscoveryClient()
	if err != nil {
		return err
	}

	// Detect if we are running under a system that implements OpenShift Security Context Constraints
	if err = utils.DetectSecurityContextConstraints(discoveryClient); err != nil {
		setupLog.Error(err, "unable to detect OpenShift Security Context Constraints presence")
		return err
	}

	if err := probeOptionalAPIs(ctx, kubeClient, conf); err != nil {
		return err
	}
	if err := resolveNodeStatusSource(conf); err != nil {
		return err
	}
	utils.SetVolumeSnapshot(conf.APIVolumeSnapshotEnabled)

	// Detect the available architectures
	if err = utils.DetectAvailableArchitectures(); err != nil {
		setupLog.Error(err, "unable to detect the available instance's architectures")
		return err
	}

	setupLog.Info("Kubernetes system metadata",
		"haveSCC", utils.HaveSecurityContextConstraints(),
		"apiPodMonitor", conf.APIPodMonitorEnabled,
		"apiVolumeSnapshot", conf.APIVolumeSnapshotEnabled,
		"apiClusterImageCatalog", conf.APIClusterImageCatalogEnabled,
		"apiNode", conf.APINodeEnabled,
		"nodeStatusSource", conf.NodeStatusSource,
		"availableArchitectures", utils.GetAvailableArchitectures(),
	)

	webhookOptions, err := buildWebhookOptions(port, conf)
	if err != nil {
		return err
	}

	managerOptions := ctrl.Options{
		Scheme:           scheme,
		Metrics:          buildMetricsOpts(metricsAddr, conf),
		LeaderElection:   leaderConfig.enable,
		LeaseDuration:    &leaderConfig.leaseDuration,
		RenewDeadline:    &leaderConfig.renewDeadline,
		LeaderElectionID: conf.GetLeaderElectionID(),
		WebhookServer:    webhook.NewServer(webhookOptions),
		PprofBindAddress: getPprofServerAddress(pprofDebug),
		// LeaderElectionReleaseOnCancel defines if the leader should step down voluntarily
		// when the Manager ends. This requires the binary to immediately end when the
		// Manager is stopped, otherwise, this setting is unsafe. Setting this significantly
		// speeds up voluntary leader transitions as the new leader don't have to wait
		// LeaseDuration time first.
		//
		// In the default scaffold provided, the program ends immediately after
		// the manager stops, so would be fine to enable this option. However,
		// if you are doing or is intended to do any operation such as perform cleanups
		// after the manager stops then its usage might be unsafe.
		LeaderElectionReleaseOnCancel: true,
	}

	cacheMode, err := filteredcache.ParseMode(conf.FilteredCacheMode)
	if err != nil {
		setupLog.Error(err, "invalid operator configuration")
		return err
	}

	// The optional kinds are cached only when their API passed the startup probe
	cacheFilter := filteredcache.Options{
		Mode:               cacheMode,
		OperatorNamespace:  conf.OperatorNamespace,
		HavePodMonitor:     conf.APIPodMonitorEnabled,
		HaveVolumeSnapshot: conf.APIVolumeSnapshotEnabled,
	}
	if conf.WatchNamespace != "" {
		cacheFilter.WatchedNamespaces = conf.WatchedNamespaces()
	}
	setupLog.Info("Operator cache", "filteredCacheMode", cacheMode)
	managerOptions.Cache = filteredcache.Apply(cacheOptions(conf), cacheFilter)

	if conf.WatchNamespace != "" {
		namespaces := conf.WatchedNamespaces()
		managerOptions.NewCache = multicache.DelegatingMultiNamespacedCacheBuilder(
			namespaces,
			conf.OperatorNamespace)
		setupLog.Info("Listening for changes", "watchNamespaces", namespaces)
	} else {
		setupLog.Info("Listening for changes on all namespaces")
	}

	restConfig := ctrl.GetConfigOrDie()
	if userAgent := operatorUserAgent(conf); userAgent != "" {
		restConfig.UserAgent = userAgent
		setupLog.Info("Operator writes are attributed to its Deployment", "userAgent", userAgent)
	}
	mgr, err := ctrl.NewManager(restConfig, managerOptions)
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		return err
	}

	if err := registerOperatorMetrics(mgr, conf, settingsFromSecret); err != nil {
		return err
	}

	webhookServer := mgr.GetWebhookServer().(*webhook.DefaultServer)
	if err := ensurePKI(ctx, kubeClient, webhookServer.Options.CertDir, conf); err != nil {
		return err
	}

	operatorClientCert, err := generateOperatorClientCertificate()
	if err != nil {
		setupLog.Error(err, "unable to generate operator client certificate")
		return err
	}

	pluginRepository := repository.New()
	if _, err := pluginRepository.RegisterUnixSocketPluginsInPath(
		conf.PluginSocketDir,
	); err != nil {
		setupLog.Error(err, "Unable to load sidecar CNPG-i plugins, skipping")
	}
	defer pluginRepository.Close()

	reloadWatch, err := filteredcache.NewReloadWatch(mgr.GetConfig(), filteredcache.ReloadWatchConfig{
		HTTPClient: mgr.GetHTTPClient(),
		Scheme:     mgr.GetScheme(),
		Mapper:     mgr.GetRESTMapper(),
	}, cacheFilter)
	if err != nil {
		setupLog.Error(err, "unable to create the reload metadata cache")
		return err
	}
	if reloadWatch != nil {
		if err := mgr.Add(reloadWatch); err != nil {
			setupLog.Error(err, "unable to add the reload metadata cache to the manager")
			return err
		}
	}

	if err := registerCacheMetrics(mgr, cacheFilter, reloadWatch); err != nil {
		setupLog.Error(err, "unable to register the operator cache metrics")
		return err
	}

	reconcilerClient, err := filteredcache.NewClient(mgr.GetClient(), mgr.GetAPIReader(), mgr.GetScheme(), cacheFilter)
	if err != nil {
		setupLog.Error(err, "unable to create the operator client")
		return err
	}

	if err = setupReconcilers(
		ctx,
		mgr,
		reconcilerClient,
		reloadWatch,
		discoveryClient,
		pluginRepository,
		operatorClientCert,
		conf,
		maxConcurrentReconciles,
	); err != nil {
		return err
	}

	if err = setupWebhooks(mgr); err != nil {
		return err
	}

	// +kubebuilder:scaffold:builder

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		return err
	}

	return nil
}

// setupReconcilers registers every operator reconciler with the manager.
func setupReconcilers(
	ctx context.Context,
	mgr ctrl.Manager,
	c client.Client,
	reloadWatch *filteredcache.ReloadWatch,
	discoveryClient discovery.DiscoveryInterface,
	pluginRepository repository.Interface,
	operatorClientCert *tls.Certificate,
	conf *configuration.Data,
	maxConcurrentReconciles int,
) error {
	clusterReconciler := controller.NewClusterReconciler(
		mgr,
		c,
		pluginRepository,
		conf.DrainTaints,
		operatorClientCert,
		webhookv1.NewClusterAdmissionGuard(mgr.GetAPIReader()),
	)
	clusterReconciler.ReloadWatch = reloadWatch
	if err := clusterReconciler.SetupWithManager(ctx, mgr, maxConcurrentReconciles); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Cluster")
		return err
	}

	if err := controller.NewBackupReconciler(
		mgr,
		c,
		discoveryClient,
		pluginRepository,
		operatorClientCert,
		webhookv1.NewBackupAdmissionGuard(),
	).SetupWithManager(ctx, mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Backup")
		return err
	}

	if err := controller.NewPluginReconciler(mgr, c, conf.OperatorNamespace, pluginRepository).
		SetupWithManager(mgr, maxConcurrentReconciles); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Plugin")
		return err
	}

	if err := (&controller.ScheduledBackupReconciler{
		Client:    c,
		Scheme:    mgr.GetScheme(),
		Recorder:  controller.NewEventRecorder(mgr, "cloudnative-pg-scheduledbackup"),
		Admission: webhookv1.NewScheduledBackupAdmissionGuard(),
	}).SetupWithManager(ctx, mgr, maxConcurrentReconciles); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "ScheduledBackup")
		return err
	}

	if err := (&controller.PoolerReconciler{
		ReloadWatch: reloadWatch,
		Client:      c,
		Scheme:      mgr.GetScheme(),
		Recorder:    controller.NewEventRecorder(mgr, "cloudnative-pg-pooler"),
		Admission:   webhookv1.NewPoolerAdmissionGuard(),
	}).SetupWithManager(ctx, mgr, maxConcurrentReconciles); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Pooler")
		return err
	}

	if err := (&controller.DatabaseRoleReconciler{
		ReloadWatch: reloadWatch,
		Client:      c,
		Scheme:      mgr.GetScheme(),
	}).SetupWithManager(mgr, maxConcurrentReconciles); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "DatabaseRole")
		return err
	}

	return nil
}

// setupWebhooks registers every admission webhook with the manager.
func setupWebhooks(mgr ctrl.Manager) error {
	if err := webhookv1.SetupClusterWebhookWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create webhook", "webhook", "Cluster", "version", "v1")
		return err
	}

	webhookv1.SetupClusterScaleWebhookWithManager(mgr)

	if err := webhookv1.SetupBackupWebhookWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create webhook", "webhook", "Backup", "version", "v1")
		return err
	}

	if err := webhookv1.SetupScheduledBackupWebhookWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create webhook", "webhook", "ScheduledBackup", "version", "v1")
		return err
	}

	if err := webhookv1.SetupPoolerWebhookWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create webhook", "webhook", "Pooler", "version", "v1")
		return err
	}

	if err := webhookv1.SetupDatabaseWebhookWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create webhook", "webhook", "Database", "version", "v1")
		return err
	}

	// Setup the handler used by the readiness and liveliness probe.
	//
	// Unfortunately the readiness of the probe is not sufficient for the operator to be
	// working correctly. The probe may be positive even when:
	//
	// 1. the CA is not yet updated inside the CRD and/or in the validating/mutating
	//    webhook configuration. In that case we have a timeout error after trying
	//    to send a POST message and getting no response message.
	//
	// 2. the webhook service and/or the CNI are being updated, e.g. when a POD is
	//    deleted. In that case we could get a "Connection refused" error message.
	mgr.GetWebhookServer().WebhookMux().HandleFunc("/readyz", readinessProbeHandler)

	return nil
}

func buildMetricsOpts(metricsAddr string, conf *configuration.Data) server.Options {
	metricsOptions := server.Options{
		BindAddress: metricsAddr,
	}

	if conf.MetricsCertDir == "" {
		setupLog.Info("Metrics server enabled without TLS")
		return metricsOptions
	}

	metricsOptions.CertName = "tls.crt"
	metricsOptions.KeyName = "tls.key"
	metricsOptions.SecureServing = true
	metricsOptions.CertDir = conf.MetricsCertDir
	setupLog.Info("Metrics server enabled with TLS", "certDir", conf.MetricsCertDir)

	return metricsOptions
}

func buildWebhookOptions(port int, conf *configuration.Data) (webhook.Options, error) {
	options := webhook.Options{
		Port:     port,
		CertDir:  certs.DefaultWebhookCertDir,
		CertName: certs.TLSCertKey,
		KeyName:  certs.TLSPrivateKeyKey,
	}
	if conf.WebhookCertDir == "" {
		return options, nil
	}

	files, err := certs.FindServingCertificate(conf.WebhookCertDir)
	if err != nil {
		setupLog.Error(err, "unable to use the webhook certificate directory", "certDir", conf.WebhookCertDir)
		return options, err
	}
	setupLog.Info("Serving the webhooks with an externally provided certificate",
		"certDir", conf.WebhookCertDir, "certName", files.CertName, "keyName", files.KeyName)

	options.CertDir = conf.WebhookCertDir
	options.CertName = files.CertName
	options.KeyName = files.KeyName
	return options, nil
}

// registerCacheMetrics registers the metrics of the operator cache. They count
// the manager cache itself, never the read-through client: a count must not
// reach the API server.
func registerCacheMetrics(
	mgr ctrl.Manager, cacheFilter filteredcache.Options, reloadWatch *filteredcache.ReloadWatch,
) error {
	// a nil *ReloadWatch in the interface would not compare equal to nil
	var metadataCounter operatormetrics.MetadataCounter
	if reloadWatch != nil {
		metadataCounter = reloadWatch
	}
	return operatormetrics.RegisterCache(
		mgr.GetCache(), mgr.Elected(), mgr.GetScheme(), filteredcache.FilteredObjects(cacheFilter), metadataCounter)
}

// probeOptionalAPIs resolves which optional APIs the operator uses, before
// the manager is built: an informer on a kind the operator is forbidden to
// list never syncs and stops the manager. Each enabled API is probed in the
// scope its informer will use. A probe that finds the API not installed or
// forbidden disables it, with a log line; any other error aborts the start,
// so that the probe runs again on the next one.
func probeOptionalAPIs(ctx context.Context, c client.Reader, conf *configuration.Data) error {
	namespaces := conf.WatchedNamespaces()

	probe := func(name string, enabled *bool, list client.ObjectList, scopes []string) error {
		if !*enabled {
			setupLog.Info("Optional API disabled by configuration", "api", name)
			return nil
		}
		// an API server that does not answer must stop the start, not hang it
		probeCtx, cancel := context.WithTimeout(ctx, optionalAPIProbeTimeout)
		defer cancel()
		available, refusedIn, err := utils.ProbeListable(probeCtx, c, list, scopes)
		if err != nil {
			setupLog.Error(err, "unable to probe an optional API", "api", name)
			return err
		}
		if !available {
			scope := "cluster-wide"
			if refusedIn != "" {
				scope = "namespace " + refusedIn
			}
			setupLog.Warning("Optional API not installed or forbidden, disabled until the operator is restarted",
				"api", name, "refusedIn", scope)
			*enabled = false
		}
		return nil
	}

	if err := probe("PodMonitor", &conf.APIPodMonitorEnabled,
		&monitoringv1.PodMonitorList{}, namespaces); err != nil {
		return err
	}
	if err := probe("VolumeSnapshot", &conf.APIVolumeSnapshotEnabled,
		&volumesnapshotv1.VolumeSnapshotList{}, namespaces); err != nil {
		return err
	}
	// ClusterImageCatalog and Node are cluster-scoped: probed cluster-wide
	// whatever the watched namespaces
	if err := probe("ClusterImageCatalog", &conf.APIClusterImageCatalogEnabled,
		&apiv1.ClusterImageCatalogList{}, nil); err != nil {
		return err
	}
	nodeAPIEnabled := conf.APINodeEnabled
	if err := probe("Node", &conf.APINodeEnabled, &corev1.NodeList{}, nil); err != nil {
		return err
	}
	if nodeAPIEnabled && !conf.APINodeEnabled {
		// found not accessible, not disabled by the configuration
		conf.SetNodeAPINotAccessible()
	}
	return nil
}

// optionalAPIProbeTimeout bounds the probe of each optional API at startup
var optionalAPIProbeTimeout = 30 * time.Second

// logProxyPropagation tells which proxy settings of the operator reach the
// workloads, by name only as their values may hold credentials, and warns
// about the settings that are not valid URLs.
func logProxyPropagation() {
	settings := specs.OperatorProxySettings()
	if len(settings) == 0 {
		setupLog.Info("No proxy setting in the environment of the operator, nothing to propagate to the workloads")
		return
	}

	summary := make([]string, 0, len(settings))
	for _, setting := range settings {
		if err := setting.Validate(); err != nil {
			setupLog.Warning("A proxy setting propagated to the workloads is not a valid URL",
				"name", setting.Name)
		}
		summary = append(summary, setting.Name)
	}
	setupLog.Info("Propagating the proxy settings of the operator to the workloads", "settings", summary)
}

// registerOperatorMetrics registers the metrics of the operator itself: what
// it manages, its configuration and whether it reads the node state
func registerOperatorMetrics(mgr manager.Manager, conf *configuration.Data, settingsFromSecret []string) error {
	if err := operatormetrics.Register(mgr.GetCache(), mgr.Elected(), conf); err != nil {
		setupLog.Error(err, "unable to register the operator metrics")
		return err
	}
	if err := operatormetrics.RegisterConfiguration(conf, settingsFromSecret); err != nil {
		setupLog.Error(err, "unable to register the operator configuration metrics")
		return err
	}
	if err := operatormetrics.RegisterNodeStatus(conf); err != nil {
		setupLog.Error(err, "unable to register the node state availability metric")
		return err
	}
	return nil
}

// resolveNodeStatusSource settles where the operator reads the state of the
// nodes from, once the optional APIs are probed, applies the fail policy of
// NODE_STATUS_UNAVAILABLE_POLICY and warns when it reads none. The Node API
// is probed once, at startup: granting the rights later needs a restart of
// the operator to be noticed
func resolveNodeStatusSource(conf *configuration.Data) error {
	if err := conf.ResolveNodeStatusSource(); err != nil {
		setupLog.Error(err, "invalid node status configuration")
		return err
	}
	if err := conf.CheckNodeStatusUnavailablePolicy(); err != nil {
		setupLog.Error(err, "refusing to start without node state")
		return err
	}
	if conf.ReadsNoNodeStatus() {
		setupLog.Warning(configuration.NodeStatusUnavailableMessage,
			"nodeStatusUnavailablePolicy", conf.GetNodeStatusUnavailablePolicy())
	}
	return nil
}

// checkLoadedConfiguration parses and validates the operator configuration
// once loaded, and logs the settings that deserve it
func checkLoadedConfiguration(conf *configuration.Data) error {
	if err := errors.Join(
		conf.ParseDefaultAndMandatoryMetadata(),
		conf.ParseMonitoringDiscoveryAnnotations(),
	); err != nil {
		setupLog.Error(err, "invalid operator configuration")
		return err
	}

	setupLog.Info("Operator configuration loaded", "configuration", conf)
	// The identity is validated again: it may come from the operator
	// ConfigMap or Secret, loaded since the first validation
	if err := errors.Join(
		validateOperatorIdentity(conf),
		conf.ValidateNodeStatusUnavailablePolicy(),
	); err != nil {
		setupLog.Error(err, "invalid operator configuration")
		return err
	}
	if conf.PropagateProxyEnv {
		logProxyPropagation()
	}
	logOwnObjectNames(conf)

	if conf.EnableWebhookNamespaceSuffix && conf.OperatorNamespace == "" {
		err := fmt.Errorf("ENABLE_WEBHOOK_NAMESPACE_SUFFIX requires OPERATOR_NAMESPACE to be set " +
			"as a pod environment variable (typically via the Downward API fieldRef.fieldPath = metadata.namespace)")
		setupLog.Error(err, "invalid webhook configuration")
		return err
	}
	if conf.EnableWebhookNamespaceSuffix &&
		(conf.MutatingWebhookConfigurationName != "" || conf.ValidatingWebhookConfigurationName != "") {
		setupLog.Info("Explicit webhook configuration names are used as given, "+
			"ENABLE_WEBHOOK_NAMESPACE_SUFFIX does not apply to them",
			"mutatingWebhookConfigurationName", conf.GetMutatingWebhookConfigurationName(),
			"validatingWebhookConfigurationName", conf.GetValidatingWebhookConfigurationName())
	}

	if !conf.IsScheduledBackupCronFormatValid() {
		setupLog.Error(
			fmt.Errorf("SCHEDULED_BACKUP_CRON_FORMAT %q is not one of %q, %q or %q", conf.ScheduledBackupCronFormat,
				utils.CronFormatSeconds, utils.CronFormatSecondsStrict, utils.CronFormatStandard),
			"invalid operator configuration, the schedules are read with the default format",
			"format", conf.GetScheduledBackupCronFormat())
	}

	return nil
}

func validateOperatorIdentity(conf *configuration.Data) error {
	if err := conf.ValidateOperatorStatusIdentity(); err != nil {
		return err
	}
	if conf.OperatorDeploymentName == "" {
		return nil
	}
	if errs := validation.IsDNS1123Subdomain(conf.OperatorDeploymentName); len(errs) > 0 {
		return fmt.Errorf("OPERATOR_DEPLOYMENT_NAME %q cannot name the operator's own objects: %s",
			conf.OperatorDeploymentName, strings.Join(errs, "; "))
	}
	return nil
}

// operatorUserAgent returns the user agent the operator presents to the API
// server when its Deployment name is reported: the API server takes the
// part before the slash as the field manager of every write, so the
// managedFields of every object the operator writes name the instance.
// Empty when the name is not reported or not known, which keeps the default
// user agent and the historical "manager" field manager
func operatorUserAgent(conf *configuration.Data) string {
	if !conf.ReportsOperatorName() || conf.OperatorDeploymentName == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s (%s/%s) cloudnative-pg/%s",
		conf.OperatorDeploymentName, versions.Version, goruntime.GOOS, goruntime.GOARCH, versions.Info.Commit)
}

// logOwnObjectNames logs the names the operator uses for its own objects when
// they follow its Deployment
func logOwnObjectNames(conf *configuration.Data) {
	if conf.OperatorDeploymentName == "" {
		return
	}
	setupLog.Info("Operator own objects named after its Deployment",
		"deploymentName", conf.OperatorDeploymentName,
		"leaderElectionID", conf.GetLeaderElectionID(),
		"caSecretName", conf.GetCaSecretName(),
		"webhookSecretName", conf.GetWebhookSecretName(),
		"webhookServiceName", conf.GetWebhookServiceName(),
		"mutatingWebhookConfigurationName", conf.GetMutatingWebhookConfigurationName(),
		"validatingWebhookConfigurationName", conf.GetValidatingWebhookConfigurationName())
}

// loadConfiguration reads the configuration from the provided configmap and
// secret, and returns the names of the settings read from the secret
func loadConfiguration(
	ctx context.Context,
	kubeClient client.Client,
	configMapName string,
	secretName string,
	conf *configuration.Data,
) ([]string, error) {
	configData := make(map[string]string)
	var fromSecret []string

	// First read the configmap if provided and store it in configData
	if configMapName != "" {
		configMapData, err := readConfigMap(ctx, kubeClient, conf.OperatorNamespace, configMapName)
		if err != nil {
			setupLog.Error(err, "unable to read ConfigMap",
				"namespace", conf.OperatorNamespace,
				"name", configMapName)
			return nil, err
		}
		for k, v := range configMapData {
			configData[k] = v
		}
	}

	// Then read the secret if provided and store it in configData, overwriting configmap's values
	if secretName != "" {
		secretData, err := readSecret(ctx, kubeClient, conf.OperatorNamespace, secretName)
		if err != nil {
			setupLog.Error(err, "unable to read Secret",
				"namespace", conf.OperatorNamespace,
				"name", secretName)
			return nil, err
		}
		for k, v := range secretData {
			configData[k] = v
			fromSecret = append(fromSecret, k)
		}
	}

	// Finally, read the config if it was provided. Reading it sets every
	// field again, from the environment, the data or the defaults: the
	// namespace found without OPERATOR_NAMESPACE must be kept.
	if len(configData) > 0 {
		operatorNamespace := conf.OperatorNamespace
		conf.ReadConfigMap(configData)
		if conf.OperatorNamespace == "" {
			conf.OperatorNamespace = operatorNamespace
		}
	}

	return fromSecret, nil
}

// logOperatorNamespace tells where the operator namespace comes from, and
// what is not done when it is unknown
func logOperatorNamespace(source configuration.OperatorNamespaceSource, conf *configuration.Data) {
	if source == configuration.OperatorNamespaceUnknown {
		setupLog.Warning("The operator namespace is unknown: OPERATOR_NAMESPACE is not set and " +
			"no service account namespace is mounted. The operator configuration ConfigMap and Secret " +
			"are not read, and the operator pull secret is not copied to Clusters and Poolers")
		return
	}

	setupLog.Info("Operator namespace", "namespace", conf.OperatorNamespace, "source", string(source))
}

// readinessProbeHandler is used to implement the readiness probe handler
func readinessProbeHandler(w http.ResponseWriter, _ *http.Request) {
	_, _ = fmt.Fprint(w, "OK")
}

// ensurePKI ensures that we have the required PKI infrastructure to make
// the operator and the clusters working
func ensurePKI(
	ctx context.Context,
	kubeClient client.Client,
	mgrCertDir string,
	conf *configuration.Data,
) error {
	if conf.WebhookCertDir != "" {
		// OLM is generating certificates for us, so we can avoid injecting/creating certificates.
		return nil
	}

	// We need to self-manage required PKI infrastructure and, unless the webhook
	// configurations are managed externally, inject the CA bundle into them.
	webhookServiceNames := conf.GetWebhookServiceNames()
	pkiConfig := certs.PublicKeyInfrastructure{
		CaSecretName:                       conf.GetCaSecretName(),
		CertDir:                            mgrCertDir,
		SecretName:                         conf.GetWebhookSecretName(),
		ServiceName:                        webhookServiceNames[0],
		AlternativeServiceNames:            webhookServiceNames[1:],
		OperatorNamespace:                  conf.OperatorNamespace,
		MutatingWebhookConfigurationName:   conf.GetMutatingWebhookConfigurationName(),
		ValidatingWebhookConfigurationName: conf.GetValidatingWebhookConfigurationName(),
		OperatorDeploymentName:             conf.OperatorDeploymentName,
		OperatorDeploymentLabelSelector:    operatorDeploymentLabelSelector,
		ManageWebhookConfigurations:        conf.ManageWebhookConfigurations,
	}
	err := pkiConfig.Setup(ctx, kubeClient)
	if err != nil {
		setupLog.Error(err, "unable to setup PKI infrastructure")
	}
	return err
}

// readConfigMap reads the configMap and returns its content as map
func readConfigMap(
	ctx context.Context,
	kubeClient client.Client,
	namespace string,
	name string,
) (map[string]string, error) {
	if name == "" {
		return nil, nil
	}

	if namespace == "" {
		return nil, nil
	}

	setupLog.Info("Loading configuration from ConfigMap",
		"namespace", namespace,
		"name", name)

	configMap := &corev1.ConfigMap{}
	err := kubeClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, configMap)
	if apierrs.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	return configMap.Data, nil
}

// readSecret reads the secret and returns its content as map
func readSecret(
	ctx context.Context,
	kubeClient client.Client,
	namespace,
	name string,
) (map[string]string, error) {
	if name == "" {
		return nil, nil
	}

	if namespace == "" {
		return nil, nil
	}

	setupLog.Info("Loading configuration from Secret",
		"namespace", namespace,
		"name", name)

	secret := &corev1.Secret{}
	err := kubeClient.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, secret)
	if apierrs.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	data := make(map[string]string)
	for k, v := range secret.Data {
		data[k] = string(v)
	}

	return data, nil
}

func generateOperatorClientCertificate() (*tls.Certificate, error) {
	commonName, err := os.Hostname()
	if err != nil {
		setupLog.Info(
			"Unable to determine hostname for operator client certificate, falling back to default common name",
			"fallback", operatorClientCertCommonName,
			"error", err.Error(),
		)
		commonName = operatorClientCertCommonName
	}
	pair, err := certs.GenerateSelfSignedClientCertificate(commonName)
	if err != nil {
		return nil, err
	}
	cert, err := pair.TLSCertificate()
	if err != nil {
		return nil, err
	}
	return &cert, nil
}

func getPprofServerAddress(enabled bool) string {
	if enabled {
		return "0.0.0.0:6060"
	}

	return ""
}
