// SPDX-FileCopyrightText: 2026 SAP SE or an SAP affiliate company and metal-onboarding-operator contributors
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	baseboardv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/baseboard/v1alpha1"

	onboardingv1alpha1 "github.com/SAP-cloud-infrastructure/metal-onboarding-operator/api/v1alpha1"
	dhcpshim "github.com/SAP-cloud-infrastructure/metal-onboarding-operator/internal/dhcp"
	"github.com/SAP-cloud-infrastructure/metal-onboarding-operator/internal/provider"
)

// fakeInventory is a trivial InventoryProvider used in unit tests.
type fakeInventory struct {
	record *provider.InventoryRecord
	err    error
}

func (f *fakeInventory) LookupByMAC(_ context.Context, _ string) (*provider.InventoryRecord, error) {
	return f.record, f.err
}

func (f *fakeInventory) LookupBySerial(_ context.Context, _ string) (*provider.InventoryRecord, error) {
	return f.record, f.err
}

// callTracker records which InventoryProvider methods were called.
type callTracker struct {
	byMACCalled    bool
	bySerialCalled bool
	macRecord      *provider.InventoryRecord
	macErr         error
	serialRecord   *provider.InventoryRecord
	serialErr      error
}

func (c *callTracker) LookupByMAC(_ context.Context, _ string) (*provider.InventoryRecord, error) {
	c.byMACCalled = true
	return c.macRecord, c.macErr
}

func (c *callTracker) LookupBySerial(_ context.Context, _ string) (*provider.InventoryRecord, error) {
	c.bySerialCalled = true
	return c.serialRecord, c.serialErr
}

func newFakeScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = dhcpshim.AddToScheme(s)
	_ = metalv1alpha1.AddToScheme(s)
	_ = baseboardv1alpha1.AddToScheme(s)
	return s
}

func fakeRedfishServer(managerType string) *httptest.Server {
	return fakeRedfishServerWithSerial(managerType, "")
}

func fakeRedfishServerWithSerial(managerType, serviceTag string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/redfish/v1" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, _ := json.Marshal(map[string]any{
			"ManagerType": managerType,
			"Oem":         map[string]any{"Dell": map[string]any{"ServiceTag": serviceTag}},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
}

const unreachableRedfish = "http://127.0.0.1:1"

var _ = Describe("LeaseController unit tests (fake client)", func() {
	const testIP = "10.0.0.1"

	newLease := func(name, mac string) *dhcpshim.Lease {
		return &dhcpshim.Lease{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       dhcpshim.LeaseSpec{MACAddress: mac, IP: testIP},
		}
	}

	It("skips and creates no BMC when ClusterGateElsewhere", func() {
		inv := &fakeInventory{record: &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateElsewhere,
			ServerName:  "some-server",
		}}

		lease := newLease("lease-2", "aa:bb:cc:dd:ee:ff")
		s := newFakeScheme()
		cl := fake.NewClientBuilder().WithScheme(s).WithObjects(lease).Build()
		r := &LeaseController{Client: cl, Scheme: s, InventoryProvider: inv}

		_, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-2"},
		})
		Expect(err).NotTo(HaveOccurred())

		bmcList := &metalv1alpha1.BMCList{}
		Expect(cl.List(context.Background(), bmcList)).To(Succeed())
		Expect(bmcList.Items).To(BeEmpty())
	})

	It("returns no error and requeues when provider returns ErrNotFound", func() {
		inv := &fakeInventory{err: provider.ErrNotFound}

		lease := newLease("lease-3", "aa:bb:cc:dd:ee:ff")
		s := newFakeScheme()
		cl := fake.NewClientBuilder().WithScheme(s).WithObjects(lease).Build()
		r := &LeaseController{Client: cl, Scheme: s, InventoryProvider: inv}

		result, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-3"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeNumerically(">", 0))
	})

	It("succeeds when Redfish is unreachable but MAC is in inventory", func() {
		inv := &fakeInventory{record: &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateBelongs,
			ServerName:  "some-server",
			OOBIP:       testIP,
			Labels:      map[string]string{},
		}}

		lease := newLease("lease-4", "aa:bb:cc:dd:ee:ff")
		s := newFakeScheme()
		cl := fake.NewClientBuilder().WithScheme(s).WithObjects(lease).Build()
		r := &LeaseController{
			Client:            cl,
			Scheme:            s,
			InventoryProvider: inv,
			RedfishBaseURL:    unreachableRedfish, // nothing listening
		}

		_, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-4"},
		})
		Expect(err).NotTo(HaveOccurred())
	})

	It("skips a Lease with no MACAddress", func() {
		inv := &fakeInventory{}
		lease := newLease("lease-empty", "")
		s := newFakeScheme()
		cl := fake.NewClientBuilder().WithScheme(s).WithObjects(lease).Build()
		r := &LeaseController{Client: cl, Scheme: s, InventoryProvider: inv}

		_, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-empty"},
		})
		Expect(err).NotTo(HaveOccurred())

		bmcList := &metalv1alpha1.BMCList{}
		Expect(cl.List(context.Background(), bmcList)).To(Succeed())
		Expect(bmcList.Items).To(BeEmpty())
	})
})

var _ = Describe("LeaseController serial-first routing (fake client)", func() {
	const testIP = "10.0.0.1"

	newLeaseWithScheme := func(name, mac string) (*dhcpshim.Lease, *runtime.Scheme) {
		lease := &dhcpshim.Lease{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       dhcpshim.LeaseSpec{MACAddress: mac, IP: testIP},
		}
		s := newFakeScheme()
		return lease, s
	}

	goodRecord := func(name string) *provider.InventoryRecord {
		return &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateBelongs,
			ServerName:  name,
			OOBIP:       testIP,
			Labels:      map[string]string{},
		}
	}

	It("calls LookupBySerial and NOT LookupByMAC when Redfish returns a ServiceTag", func() {
		srv := fakeRedfishServerWithSerial("iDRAC", "SVC-1234")
		DeferCleanup(srv.Close)

		tracker := &callTracker{
			serialRecord: goodRecord("server-serial"),
		}
		lease, s := newLeaseWithScheme("lease-serial", "aa:bb:cc:dd:ee:ff")
		cl := fake.NewClientBuilder().WithScheme(s).WithObjects(lease).Build()
		r := &LeaseController{
			Client:              cl,
			Scheme:              s,
			InventoryProvider:   tracker,
			RedfishBaseURL:      srv.URL,
			RedfishProbeTimeout: 2 * time.Second,
		}

		_, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-serial"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(tracker.bySerialCalled).To(BeTrue())
		Expect(tracker.byMACCalled).To(BeFalse())
	})

	It("skips LookupBySerial and calls LookupByMAC when Redfish is unreachable", func() {
		tracker := &callTracker{
			macRecord: goodRecord("server-mac"),
		}
		lease, s := newLeaseWithScheme("lease-mac-fallback", "aa:bb:cc:dd:ee:ff")
		cl := fake.NewClientBuilder().WithScheme(s).WithObjects(lease).Build()
		r := &LeaseController{
			Client:              cl,
			Scheme:              s,
			InventoryProvider:   tracker,
			RedfishBaseURL:      unreachableRedfish, // unreachable
			RedfishProbeTimeout: 100 * time.Millisecond,
		}

		_, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-mac-fallback"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(tracker.bySerialCalled).To(BeFalse())
		Expect(tracker.byMACCalled).To(BeTrue())
	})

	It("falls through to LookupByMAC when LookupBySerial returns ErrNotFound", func() {
		srv := fakeRedfishServerWithSerial("iDRAC", "SERIAL-NOT-FOUND")
		DeferCleanup(srv.Close)

		tracker := &callTracker{
			serialErr: provider.ErrNotFound,
			macRecord: goodRecord("server-mac"),
		}
		lease, s := newLeaseWithScheme("lease-serial-miss", "aa:bb:cc:dd:ee:ff")
		cl := fake.NewClientBuilder().WithScheme(s).WithObjects(lease).Build()
		r := &LeaseController{
			Client:              cl,
			Scheme:              s,
			InventoryProvider:   tracker,
			RedfishBaseURL:      srv.URL,
			RedfishProbeTimeout: 2 * time.Second,
		}

		_, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-serial-miss"},
		})
		// managerType is already known from first probe, so no error
		Expect(err).NotTo(HaveOccurred())
		Expect(tracker.bySerialCalled).To(BeTrue())
		Expect(tracker.byMACCalled).To(BeTrue())
	})
})

var _ = Describe("LeaseController annotation tests (fake client)", func() {
	const testIP = "10.0.0.1"

	newLeaseWithScheme := func(name, mac string) (*dhcpshim.Lease, *runtime.Scheme) {
		lease := &dhcpshim.Lease{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       dhcpshim.LeaseSpec{MACAddress: mac, IP: testIP},
		}
		s := newFakeScheme()
		return lease, s
	}

	It("patches bmc-unreachable annotation when Redfish unreachable and MAC not found", func() {
		inv := &fakeInventory{err: provider.ErrNotFound}
		lease, s := newLeaseWithScheme("lease-ann-unreachable", "aa:bb:cc:dd:ee:ff")
		cl := fake.NewClientBuilder().WithScheme(s).WithObjects(lease).Build()
		r := &LeaseController{
			Client:              cl,
			Scheme:              s,
			InventoryProvider:   inv,
			RedfishBaseURL:      unreachableRedfish,
			RedfishProbeTimeout: 100 * time.Millisecond,
		}

		result, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-ann-unreachable"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeNumerically(">", 0))

		updated := &dhcpshim.Lease{}
		Expect(cl.Get(context.Background(), types.NamespacedName{Name: "lease-ann-unreachable"}, updated)).To(Succeed())
		Expect(updated.Annotations).To(HaveKeyWithValue(annotationOnboardState, onboardStateBMCUnreachable))
	})

	It("patches serial-not-found annotation when Redfish responds but serial not found and MAC not found", func() {
		srv := fakeRedfishServerWithSerial("iDRAC", "MISSING-SERIAL")
		DeferCleanup(srv.Close)

		tracker := &callTracker{
			serialErr: provider.ErrNotFound,
			macErr:    provider.ErrNotFound,
		}
		lease, s := newLeaseWithScheme("lease-ann-serial", "aa:bb:cc:dd:ee:ff")
		cl := fake.NewClientBuilder().WithScheme(s).WithObjects(lease).Build()
		r := &LeaseController{
			Client:              cl,
			Scheme:              s,
			InventoryProvider:   tracker,
			RedfishBaseURL:      srv.URL,
			RedfishProbeTimeout: 2 * time.Second,
		}

		result, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-ann-serial"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeNumerically(">", 0))

		updated := &dhcpshim.Lease{}
		Expect(cl.Get(context.Background(), types.NamespacedName{Name: "lease-ann-serial"}, updated)).To(Succeed())
		Expect(updated.Annotations).To(HaveKeyWithValue(annotationOnboardState, onboardStateSerialNotFound))
	})
})

var _ = Describe("LeaseController BMCCertificate creation (fake client)", func() {
	const (
		testMAC    = "aa:bb:cc:dd:ee:ff"
		testIP     = "10.0.0.1"
		serverName = "cert-server"
		signer     = "clusterissuers.cert-manager.io/my-issuer"
	)

	var srv *httptest.Server
	BeforeEach(func() {
		srv = fakeRedfishServer("iDRAC")
	})
	AfterEach(func() { srv.Close() })

	newLease := func(name string) *dhcpshim.Lease {
		return &dhcpshim.Lease{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       dhcpshim.LeaseSpec{MACAddress: testMAC, IP: testIP},
		}
	}

	// enabledBMC returns a BMC CR already in the Enabled state so the certificate
	// gate passes on the first reconcile.
	enabledBMC := func() *metalv1alpha1.BMC {
		return &metalv1alpha1.BMC{
			ObjectMeta: metav1.ObjectMeta{Name: serverName},
			Status:     metalv1alpha1.BMCStatus{State: metalv1alpha1.BMCStateEnabled},
		}
	}

	certConfig := &BMCCertificateConfig{
		SignerName:    signer,
		RenewalWindow: metav1.Duration{Duration: 720 * time.Hour},
	}

	It("creates a BMCCertificate when the BMC is Enabled", func() {
		const bmcHostname = "cert-server.bmc.example.com"
		inv := &fakeInventory{record: &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateBelongs,
			ServerName:  serverName,
			OOBIP:       testIP,
			BMCHostname: bmcHostname,
		}}
		lease := newLease("lease-cert-ok")
		s := newFakeScheme()
		cl := fake.NewClientBuilder().WithScheme(s).
			WithObjects(lease, enabledBMC()).
			WithStatusSubresource(&metalv1alpha1.BMC{}).
			Build()
		r := &LeaseController{
			Client:            cl,
			Scheme:            s,
			InventoryProvider: inv,
			RedfishBaseURL:    srv.URL,
			BMCCertificate:    certConfig,
		}

		_, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-cert-ok"},
		})
		Expect(err).NotTo(HaveOccurred())

		cert := &baseboardv1alpha1.BMCCertificate{}
		Expect(cl.Get(context.Background(), types.NamespacedName{Name: serverName}, cert)).To(Succeed())
		Expect(cert.Spec.SignerName).To(Equal(signer))
		Expect(cert.Spec.RenewalWindow.Duration).To(Equal(720 * time.Hour))
		Expect(cert.Spec.BMCRef).NotTo(BeNil())
		Expect(cert.Spec.BMCRef.Name).To(Equal(serverName))
		// SANs are derived per-BMC from the BMC hostname and OOB IP; CommonName is left
		// unset so the maintenance-operator falls back to the BMC hostname.
		Expect(cert.Spec.DNSNames).To(Equal([]string{bmcHostname}))
		Expect(cert.Spec.IPAddresses).To(Equal([]string{testIP}))
		Expect(cert.Spec.CommonName).To(BeEmpty())
	})

	It("does not create a BMCCertificate and requeues when the BMC is not Enabled", func() {
		inv := &fakeInventory{record: &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateBelongs,
			ServerName:  serverName,
			OOBIP:       testIP,
		}}
		lease := newLease("lease-cert-pending")
		s := newFakeScheme()
		// No pre-existing BMC: the controller creates it with empty status.
		cl := fake.NewClientBuilder().WithScheme(s).
			WithObjects(lease).
			WithStatusSubresource(&metalv1alpha1.BMC{}).
			Build()
		r := &LeaseController{
			Client:            cl,
			Scheme:            s,
			InventoryProvider: inv,
			RedfishBaseURL:    srv.URL,
			BMCCertificate:    certConfig,
		}

		result, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-cert-pending"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeNumerically(">", 0))

		cert := &baseboardv1alpha1.BMCCertificate{}
		err = cl.Get(context.Background(), types.NamespacedName{Name: serverName}, cert)
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	})

	It("does not create a BMCCertificate when no config is set", func() {
		inv := &fakeInventory{record: &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateBelongs,
			ServerName:  serverName,
			OOBIP:       testIP,
		}}
		lease := newLease("lease-cert-nil")
		s := newFakeScheme()
		cl := fake.NewClientBuilder().WithScheme(s).
			WithObjects(lease, enabledBMC()).
			WithStatusSubresource(&metalv1alpha1.BMC{}).
			Build()
		r := &LeaseController{
			Client:            cl,
			Scheme:            s,
			InventoryProvider: inv,
			RedfishBaseURL:    srv.URL,
			// BMCCertificate intentionally nil.
		}

		_, err := r.Reconcile(context.Background(), ctrl.Request{
			NamespacedName: types.NamespacedName{Name: "lease-cert-nil"},
		})
		Expect(err).NotTo(HaveOccurred())

		certList := &baseboardv1alpha1.BMCCertificateList{}
		Expect(cl.List(context.Background(), certList)).To(Succeed())
		Expect(certList.Items).To(BeEmpty())

		// Onboarding still completes.
		updated := &dhcpshim.Lease{}
		Expect(cl.Get(context.Background(), types.NamespacedName{Name: "lease-cert-nil"}, updated)).To(Succeed())
		Expect(updated.Annotations).To(HaveKeyWithValue(annotationOnboardState, onboardStateComplete))
	})

	It("is idempotent: reconciling twice produces one BMCCertificate", func() {
		inv := &fakeInventory{record: &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateBelongs,
			ServerName:  serverName,
			OOBIP:       testIP,
		}}
		lease := newLease("lease-cert-idem")
		s := newFakeScheme()
		cl := fake.NewClientBuilder().WithScheme(s).
			WithObjects(lease, enabledBMC()).
			WithStatusSubresource(&metalv1alpha1.BMC{}).
			Build()
		r := &LeaseController{
			Client:            cl,
			Scheme:            s,
			InventoryProvider: inv,
			RedfishBaseURL:    srv.URL,
			BMCCertificate:    certConfig,
		}

		req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "lease-cert-idem"}}
		for range 2 {
			_, err := r.Reconcile(context.Background(), req)
			Expect(err).NotTo(HaveOccurred())
		}

		certList := &baseboardv1alpha1.BMCCertificateList{}
		Expect(cl.List(context.Background(), certList)).To(Succeed())
		Expect(certList.Items).To(HaveLen(1))
	})
})

var _ = Describe("LeaseController integration tests (envtest)", func() {
	const (
		testMAC        = "aa:bb:cc:dd:ee:ff"
		testIP         = "10.0.0.1"
		serverName     = "rabc12-bb01"
		testRegionEuDe = "eu-de-1"
		labelRegion    = "topology.kubernetes.io/region"
	)

	var redfishServer *httptest.Server
	BeforeEach(func() {
		redfishServer = fakeRedfishServer("iDRAC")
	})
	AfterEach(func() {
		redfishServer.Close()
	})

	newLease := func(name string) *dhcpshim.Lease {
		return &dhcpshim.Lease{
			ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf("%s-%d", name, time.Now().UnixNano()),
			},
			Spec: dhcpshim.LeaseSpec{MACAddress: testMAC, IP: testIP},
		}
	}

	It("creates a BMC with correct annotations, labels, and spec", func() {
		inv := &fakeInventory{record: &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateBelongs,
			ServerName:  serverName,
			OOBIP:       testIP,
			Labels: map[string]string{
				labelRegion: testRegionEuDe,
			},
		}}

		lease := newLease("bmc-create")
		Expect(k8sClient.Create(ctx, lease)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, lease) })

		r := &LeaseController{
			Client:            k8sClient,
			Scheme:            k8sClient.Scheme(),
			InventoryProvider: inv,
			RedfishBaseURL:    redfishServer.URL,
		}

		_, err := r.Reconcile(ctx, ctrl.Request{
			NamespacedName: client.ObjectKeyFromObject(lease),
		})
		Expect(err).NotTo(HaveOccurred())

		bmc := &metalv1alpha1.BMC{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: serverName}, bmc)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, bmc) })

		Expect(bmc.Annotations).To(HaveKeyWithValue(annotationBootstrap, "true"))
		Expect(bmc.Annotations).To(HaveKeyWithValue(annotationManagerType, "iDRAC"))
		Expect(bmc.Labels).To(HaveKeyWithValue(labelRegion, testRegionEuDe))
		Expect(bmc.Spec.Protocol.Name).To(Equal(metalv1alpha1.ProtocolNameRedfish))
		Expect(bmc.Spec.Protocol.Port).To(Equal(int32(443)))
	})

	It("is idempotent: reconciling twice produces one BMC unchanged", func() {
		uniqueServer := fmt.Sprintf("server-%d", time.Now().UnixNano())
		inv := &fakeInventory{record: &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateBelongs,
			ServerName:  uniqueServer,
			OOBIP:       testIP,
			Labels:      map[string]string{},
		}}

		lease := newLease("bmc-idem")
		Expect(k8sClient.Create(ctx, lease)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, lease) })

		r := &LeaseController{
			Client:            k8sClient,
			Scheme:            k8sClient.Scheme(),
			InventoryProvider: inv,
			RedfishBaseURL:    redfishServer.URL,
		}

		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(lease)}
		for range 2 {
			_, err := r.Reconcile(ctx, req)
			Expect(err).NotTo(HaveOccurred())
		}

		bmcList := &metalv1alpha1.BMCList{}
		Expect(k8sClient.List(ctx, bmcList)).To(Succeed())
		found := 0
		for _, b := range bmcList.Items {
			if b.Name == uniqueServer {
				found++
				_ = k8sClient.Delete(ctx, &b)
			}
		}
		Expect(found).To(Equal(1))
	})

	It("patches complete annotation on the Lease after successful BMC creation", func() {
		uniqueServer := fmt.Sprintf("server-complete-%d", time.Now().UnixNano())
		inv := &fakeInventory{record: &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateBelongs,
			ServerName:  uniqueServer,
			OOBIP:       testIP,
			Labels:      map[string]string{},
		}}

		lease := newLease("bmc-complete")
		Expect(k8sClient.Create(ctx, lease)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, lease) })

		r := &LeaseController{
			Client:            k8sClient,
			Scheme:            k8sClient.Scheme(),
			InventoryProvider: inv,
			RedfishBaseURL:    redfishServer.URL,
		}

		_, err := r.Reconcile(ctx, ctrl.Request{
			NamespacedName: client.ObjectKeyFromObject(lease),
		})
		Expect(err).NotTo(HaveOccurred())

		bmcList := &metalv1alpha1.BMCList{}
		Expect(k8sClient.List(ctx, bmcList)).To(Succeed())
		for _, b := range bmcList.Items {
			if b.Name == uniqueServer {
				DeferCleanup(func() { _ = k8sClient.Delete(ctx, &b) })
			}
		}

		updated := &dhcpshim.Lease{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(lease), updated)).To(Succeed())
		Expect(updated.Annotations).To(HaveKeyWithValue(annotationOnboardState, onboardStateComplete))
	})

	It("updates labels on an existing BMC when MetalCluster labels change", func() {
		uniqueServer := fmt.Sprintf("server-label-drift-%d", time.Now().UnixNano())

		inv := &fakeInventory{record: &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateBelongs,
			ServerName:  uniqueServer,
			OOBIP:       testIP,
			Labels:      map[string]string{labelRegion: testRegionEuDe},
		}}

		lease := newLease("bmc-label-drift")
		Expect(k8sClient.Create(ctx, lease)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, lease) })

		r := &LeaseController{
			Client:            k8sClient,
			Scheme:            k8sClient.Scheme(),
			InventoryProvider: inv,
			RedfishBaseURL:    redfishServer.URL,
		}

		// First reconcile: creates the BMC with initial labels.
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(lease)})
		Expect(err).NotTo(HaveOccurred())

		bmc := &metalv1alpha1.BMC{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: uniqueServer}, bmc)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, bmc) })
		Expect(bmc.Labels).To(HaveKeyWithValue(labelRegion, testRegionEuDe))

		// Simulate MetalCluster label update: provider now returns updated labels.
		inv.record.Labels = map[string]string{
			labelRegion:                   testRegionEuDe,
			"topology.kubernetes.io/zone": "eu-de-1a",
		}

		// Second reconcile (triggered by MetalCluster watch): labels should be updated.
		_, err = r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(lease)})
		Expect(err).NotTo(HaveOccurred())

		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: uniqueServer}, bmc)).To(Succeed())
		Expect(bmc.Labels).To(HaveKeyWithValue(labelRegion, testRegionEuDe))
		Expect(bmc.Labels).To(HaveKeyWithValue("topology.kubernetes.io/zone", "eu-de-1a"))
	})

	It("updates hostname on an existing BMC when inventory changes, and warns on IP drift", func() {
		uniqueServer := fmt.Sprintf("server-spec-drift-%d", time.Now().UnixNano())
		initialHostname := "bmc-initial.example.com"

		inv := &fakeInventory{record: &provider.InventoryRecord{
			ClusterGate: provider.ClusterGateBelongs,
			ServerName:  uniqueServer,
			OOBIP:       testIP,
			BMCHostname: initialHostname,
			Labels:      map[string]string{},
		}}

		lease := newLease("bmc-spec-drift")
		Expect(k8sClient.Create(ctx, lease)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, lease) })

		r := &LeaseController{
			Client:            k8sClient,
			Scheme:            k8sClient.Scheme(),
			InventoryProvider: inv,
			RedfishBaseURL:    redfishServer.URL,
		}

		// First reconcile: creates the BMC with initial IP and hostname.
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(lease)})
		Expect(err).NotTo(HaveOccurred())

		bmc := &metalv1alpha1.BMC{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: uniqueServer}, bmc)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, bmc) })
		Expect(bmc.Spec.Endpoint.IP.String()).To(Equal(testIP))
		Expect(bmc.Spec.Hostname).NotTo(BeNil())
		Expect(*bmc.Spec.Hostname).To(Equal(initialHostname))

		// Simulate inventory update: new IP and hostname.
		newHostname := "bmc-updated.example.com"
		inv.record.OOBIP = "10.0.0.2"
		inv.record.BMCHostname = newHostname

		// Second reconcile: spec.access is immutable so the IP must not change;
		// hostname is mutable and should be updated.
		_, err = r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(lease)})
		Expect(err).NotTo(HaveOccurred())

		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: uniqueServer}, bmc)).To(Succeed())
		Expect(bmc.Spec.Endpoint.IP.String()).To(Equal(testIP), "IP must not change because spec.access is immutable")
		Expect(bmc.Spec.Hostname).NotTo(BeNil())
		Expect(*bmc.Spec.Hostname).To(Equal(newHostname))
	})

	It("metalClusterToLeases enqueues all leases only for the matching cluster name", func() {
		clusterName := "test-cluster"

		lease1 := newLease("enqueue-lease-1")
		lease2 := newLease("enqueue-lease-2")
		Expect(k8sClient.Create(ctx, lease1)).To(Succeed())
		Expect(k8sClient.Create(ctx, lease2)).To(Succeed())
		DeferCleanup(func() {
			_ = k8sClient.Delete(ctx, lease1)
			_ = k8sClient.Delete(ctx, lease2)
		})

		r := &LeaseController{
			Client:       k8sClient,
			Scheme:       k8sClient.Scheme(),
			ClusterNames: []string{clusterName},
		}

		mc := &onboardingv1alpha1.MetalCluster{
			ObjectMeta: metav1.ObjectMeta{Name: clusterName},
		}
		reqs := r.metalClusterToLeases(ctx, mc)
		Expect(reqs).NotTo(BeEmpty())

		// A different MetalCluster name produces no requests when ClusterName is set.
		mcOther := &onboardingv1alpha1.MetalCluster{
			ObjectMeta: metav1.ObjectMeta{Name: "other-cluster"},
		}
		Expect(r.metalClusterToLeases(ctx, mcOther)).To(BeEmpty())
	})

	It("metalClusterToLeases enqueues all leases for any MetalCluster when ClusterName is empty", func() {
		lease1 := newLease("enqueue-any-lease-1")
		lease2 := newLease("enqueue-any-lease-2")
		Expect(k8sClient.Create(ctx, lease1)).To(Succeed())
		Expect(k8sClient.Create(ctx, lease2)).To(Succeed())
		DeferCleanup(func() {
			_ = k8sClient.Delete(ctx, lease1)
			_ = k8sClient.Delete(ctx, lease2)
		})

		r := &LeaseController{
			Client: k8sClient,
			Scheme: k8sClient.Scheme(),
			// ClusterNames intentionally empty
		}

		for _, name := range []string{"cluster-a", "cluster-b"} {
			mc := &onboardingv1alpha1.MetalCluster{
				ObjectMeta: metav1.ObjectMeta{Name: name},
			}
			Expect(r.metalClusterToLeases(ctx, mc)).NotTo(BeEmpty())
		}
	})
})
