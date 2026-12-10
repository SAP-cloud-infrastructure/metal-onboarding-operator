// SPDX-FileCopyrightText: 2026 SAP SE or an SAP affiliate company and metal-onboarding-operator contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/tls"
	"flag"
	"os"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	baseboardv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/baseboard/v1alpha1"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"

	onboardingv1alpha1 "github.com/SAP-cloud-infrastructure/metal-onboarding-operator/api/v1alpha1"
	"github.com/SAP-cloud-infrastructure/metal-onboarding-operator/internal/controller"
	dhcpshim "github.com/SAP-cloud-infrastructure/metal-onboarding-operator/internal/dhcp"
	metalclusterprovider "github.com/SAP-cloud-infrastructure/metal-onboarding-operator/internal/provider/metalcluster"
	// +kubebuilder:scaffold:imports
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(dhcpshim.AddToScheme(scheme))
	utilruntime.Must(metalv1alpha1.AddToScheme(scheme))
	utilruntime.Must(onboardingv1alpha1.AddToScheme(scheme))
	utilruntime.Must(baseboardv1alpha1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

// nolint:gocyclo
func main() {
	var metricsAddr string
	var metricsCertPath, metricsCertName, metricsCertKey string
	var webhookCertPath, webhookCertName, webhookCertKey string
	var enableLeaderElection bool
	var probeAddr string
	var secureMetrics bool
	var enableHTTP2 bool
	var clusterName string
	var redfishProbeTimeout time.Duration
	var redfishBaseURL string
	var tlsOpts []func(*tls.Config)

	// BMCUserSet config — when setupCredentialRefName is empty, no BMCUserSet is created.
	var bmcUserSetSetupCredentialRefName string
	var bmcUserSetSetupCredentialRefNamespace string
	var bmcUserSetFactoryUserNames string
	var bmcUserSetRotationStrategy string
	var bmcUserSetUserName string
	var bmcUserSetRoleID string
	var bmcUserSetRotationPeriod time.Duration
	var bmcUserSetCredentialSecretNamespace string

	// BMCCertificate config — when signerName is empty, no BMCCertificate is created.
	var bmcCertificateSignerName string
	var bmcCertificateRenewalWindow time.Duration
	var bmcCertificateAutoApprove bool
	var bmcCertificateCommonName string
	var bmcCertificateDNSNames string
	var bmcCertificateOrg string
	var bmcCertificateOrgUnit string
	var bmcCertificateCountry string
	var bmcCertificateState string
	var bmcCertificateCity string

	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", true,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	flag.StringVar(&webhookCertPath, "webhook-cert-path", "", "The directory that contains the webhook certificate.")
	flag.StringVar(&webhookCertName, "webhook-cert-name", "tls.crt", "The name of the webhook certificate file.")
	flag.StringVar(&webhookCertKey, "webhook-cert-key", "tls.key", "The name of the webhook key file.")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "",
		"The directory that contains the metrics server certificate.")
	flag.StringVar(&metricsCertName, "metrics-cert-name", "tls.crt", "The name of the metrics server certificate file.")
	flag.StringVar(&metricsCertKey, "metrics-cert-key", "tls.key", "The name of the metrics server key file.")
	flag.BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	flag.StringVar(&clusterName, "cluster-name", "",
		"Name of the MetalCluster CR to use for server inventory lookups. Required.")
	flag.DurationVar(&redfishProbeTimeout, "redfish-probe-timeout", 3*time.Second,
		"Timeout for the initial unauthenticated Redfish probe used for serial number discovery.")
	flag.StringVar(&redfishBaseURL, "redfish-base-url", "",
		"Override Redfish endpoint base URL (e.g. https://fake-redfish for local dev). When empty, uses https://<lease-IP>.")
	flag.StringVar(&bmcUserSetSetupCredentialRefName, "bmc-userset-setup-credential-ref-name", "",
		"Name of the Secret (in --bmc-userset-setup-credential-ref-namespace) holding the factory BMC credential "+
			"used to bootstrap new BMCUserSets. When empty, no BMCUserSet is created.")
	flag.StringVar(&bmcUserSetSetupCredentialRefNamespace, "bmc-userset-setup-credential-ref-namespace", "metal-servers",
		"Namespace of the setup credential Secret referenced by --bmc-userset-setup-credential-ref-name.")
	flag.StringVar(&bmcUserSetFactoryUserNames, "bmc-userset-factory-usernames", "support",
		"Comma-separated list of factory BMC usernames to rotate after bootstrap.")
	flag.StringVar(&bmcUserSetRotationStrategy, "bmc-userset-rotation-strategy",
		string(baseboardv1alpha1.RotationStrategyDualAccount),
		"BMCUserSet rotation strategy: DualAccount or SingleAccount.")
	flag.StringVar(&bmcUserSetUserName, "bmc-userset-username", "metal",
		"Username for the managed BMC account created by the BMCUserSet.")
	flag.StringVar(&bmcUserSetRoleID, "bmc-userset-role-id", "Administrator",
		"Redfish role ID for the managed BMC account.")
	flag.DurationVar(&bmcUserSetRotationPeriod, "bmc-userset-rotation-period", 720*time.Hour,
		"How often the managed BMC account password is rotated.")
	flag.StringVar(&bmcUserSetCredentialSecretNamespace, "bmc-userset-credential-secret-namespace", "metal-servers",
		"Namespace in which stable credential Secrets are created by the BMCUserSet.")

	flag.StringVar(&bmcCertificateSignerName, "bmc-certificate-signer-name", "",
		"Signer to request when creating the BMCCertificate CSR (e.g. "+
			"clusterissuers.cert-manager.io/my-issuer or metal.ironcore.dev/bmc-https). "+
			"When empty, no BMCCertificate is created.")
	flag.DurationVar(&bmcCertificateRenewalWindow, "bmc-certificate-renewal-window", 720*time.Hour,
		"How far before expiry to begin certificate renewal.")
	flag.BoolVar(&bmcCertificateAutoApprove, "bmc-certificate-auto-approve", false,
		"Whether the maintenance operator auto-approves its own CSR. "+
			"Set true only in isolated, trusted environments.")
	flag.StringVar(&bmcCertificateCommonName, "bmc-certificate-common-name", "",
		"Common Name (CN) for the CSR. When empty, defaults to the BMC hostname.")
	flag.StringVar(&bmcCertificateDNSNames, "bmc-certificate-dns-names", "",
		"Comma-separated list of DNS Subject Alternative Names to include in the CSR.")
	flag.StringVar(&bmcCertificateOrg, "bmc-certificate-org", "",
		"CSR subject Organization (O).")
	flag.StringVar(&bmcCertificateOrgUnit, "bmc-certificate-org-unit", "",
		"CSR subject Organizational Unit (OU).")
	flag.StringVar(&bmcCertificateCountry, "bmc-certificate-country", "",
		"CSR subject Country (C), two-letter ISO 3166-1 code.")
	flag.StringVar(&bmcCertificateState, "bmc-certificate-state", "",
		"CSR subject State/Province (ST).")
	flag.StringVar(&bmcCertificateCity, "bmc-certificate-city", "",
		"CSR subject City/Locality (L).")

	opts := zap.Options{
		Development: true,
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	if clusterName == "" {
		setupLog.Info("--cluster-name not set; MetalCluster watch will trigger on any MetalCluster CR change")
	}
	if bmcUserSetSetupCredentialRefName == "" {
		setupLog.Info("--bmc-userset-setup-credential-ref-name not set; BMCUserSet creation disabled")
	}
	if bmcCertificateSignerName == "" {
		setupLog.Info("--bmc-certificate-signer-name not set; BMCCertificate creation disabled")
	}

	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("disabling http/2")
		c.NextProtos = []string{"http/1.1"}
	}

	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	webhookTLSOpts := tlsOpts
	webhookServerOptions := webhook.Options{
		TLSOpts: webhookTLSOpts,
	}

	if len(webhookCertPath) > 0 {
		setupLog.Info("Initializing webhook certificate watcher using provided certificates",
			"webhook-cert-path", webhookCertPath, "webhook-cert-name", webhookCertName, "webhook-cert-key", webhookCertKey)

		webhookServerOptions.CertDir = webhookCertPath
		webhookServerOptions.CertName = webhookCertName
		webhookServerOptions.KeyName = webhookCertKey
	}

	webhookServer := webhook.NewServer(webhookServerOptions)

	metricsServerOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		TLSOpts:       tlsOpts,
	}

	if secureMetrics {
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	if len(metricsCertPath) > 0 {
		setupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", metricsCertPath, "metrics-cert-name", metricsCertName, "metrics-cert-key", metricsCertKey)

		metricsServerOptions.CertDir = metricsCertPath
		metricsServerOptions.CertName = metricsCertName
		metricsServerOptions.KeyName = metricsCertKey
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsServerOptions,
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "71df65af.metal.ironcore.dev",
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	if err := (&controller.LeaseController{
		Client:              mgr.GetClient(),
		Scheme:              mgr.GetScheme(),
		InventoryProvider:   metalclusterprovider.New(mgr.GetClient(), clusterName),
		EventRecorder:       mgr.GetEventRecorderFor("lease-controller"), //nolint:staticcheck
		ClusterName:         clusterName,
		RedfishProbeTimeout: redfishProbeTimeout,
		RedfishBaseURL:      redfishBaseURL,
		BMCUserSet: buildBMCUserSetConfig(
			bmcUserSetSetupCredentialRefName,
			bmcUserSetSetupCredentialRefNamespace,
			bmcUserSetFactoryUserNames,
			bmcUserSetRotationStrategy,
			bmcUserSetUserName,
			bmcUserSetRoleID,
			bmcUserSetRotationPeriod,
			bmcUserSetCredentialSecretNamespace,
		),
		BMCCertificate: buildBMCCertificateConfig(
			bmcCertificateSignerName,
			bmcCertificateRenewalWindow,
			bmcCertificateAutoApprove,
			bmcCertificateCommonName,
			bmcCertificateDNSNames,
			bmcCertificateOrg,
			bmcCertificateOrgUnit,
			bmcCertificateCountry,
			bmcCertificateState,
			bmcCertificateCity,
		),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Lease")
		os.Exit(1)
	}
	// +kubebuilder:scaffold:builder

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager",
		"cluster-name", clusterName,
		"leader-elect", enableLeaderElection,
	)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

func buildBMCUserSetConfig(
	credentialRefName, credentialRefNamespace string,
	factoryUserNames, rotationStrategy, userName, roleID string,
	rotationPeriod time.Duration,
	credentialSecretNamespace string,
) *controller.BMCUserSetConfig {
	if credentialRefName == "" {
		return nil
	}
	var userNames []string
	for _, n := range splitComma(factoryUserNames) {
		if n != "" {
			userNames = append(userNames, n)
		}
	}
	return &controller.BMCUserSetConfig{
		SetupCredentialRef: corev1.SecretReference{
			Name:      credentialRefName,
			Namespace: credentialRefNamespace,
		},
		FactoryUserNames:          userNames,
		RotationStrategy:          baseboardv1alpha1.RotationStrategy(rotationStrategy),
		UserName:                  userName,
		RoleID:                    roleID,
		RotationPeriod:            metav1.Duration{Duration: rotationPeriod},
		CredentialSecretNamespace: credentialSecretNamespace,
	}
}

func buildBMCCertificateConfig(
	signerName string,
	renewalWindow time.Duration,
	autoApprove bool,
	commonName, dnsNames, org, orgUnit, country, state, city string,
) *controller.BMCCertificateConfig {
	if signerName == "" {
		return nil
	}
	var names []string
	for _, n := range splitComma(dnsNames) {
		if n != "" {
			names = append(names, n)
		}
	}
	return &controller.BMCCertificateConfig{
		SignerName:         signerName,
		RenewalWindow:      metav1.Duration{Duration: renewalWindow},
		AutoApprove:        &autoApprove,
		CommonName:         commonName,
		DNSNames:           names,
		Organization:       org,
		OrganizationalUnit: orgUnit,
		Country:            country,
		State:              state,
		City:               city,
	}
}

func splitComma(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			if part := s[start:i]; part != "" {
				out = append(out, part)
			}
			start = i + 1
		}
	}
	return out
}
