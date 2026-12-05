/*
Copyright 2026. projectsveltos.io. All rights reserved.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controllers_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/klog/v2/textlogger"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/projectsveltos/healthcheck-manager/controllers"
	libsveltosv1beta1 "github.com/projectsveltos/libsveltos/api/v1beta1"
	"github.com/projectsveltos/libsveltos/lib/deployer"
)

// A RoleRequest can ask for the ServiceAccount representing a tenant admin to be created, in the managed cluster,
// in a namespace other than the Sveltos one. healthcheck-manager tells sveltos-agent which namespace by setting an
// annotation on the HealthCheck it deploys.
var _ = Describe("HealthCheck deployed for a tenant admin", func() {
	var (
		clusterNamespace string
		clusterName      string
		tenantNamespace  string
		tenantName       string
	)

	BeforeEach(func() {
		clusterNamespace = randomString()
		clusterName = randomString()
		tenantNamespace = randomString()
		tenantName = randomString()
	})

	getTenantLabels := func() map[string]string {
		return map[string]string{
			libsveltosv1beta1.ServiceAccountNamespaceLabel: tenantNamespace,
			libsveltosv1beta1.ServiceAccountNameLabel:      tenantName,
		}
	}

	// createRoleRequest creates a RoleRequest for the tenant admin, with the given status in the cluster
	createRoleRequest := func(managedClusterNamespace, cluster, tenant string,
		status libsveltosv1beta1.SveltosFeatureStatus) {

		roleRequest := &libsveltosv1beta1.RoleRequest{
			ObjectMeta: metav1.ObjectMeta{Name: randomString()},
			Spec: libsveltosv1beta1.RoleRequestSpec{
				ServiceAccountNamespace:               tenantNamespace,
				ServiceAccountName:                    tenant,
				ManagedClusterServiceAccountNamespace: managedClusterNamespace,
			},
		}
		Expect(testEnv.Create(context.TODO(), roleRequest)).To(Succeed())
		DeferCleanup(func() {
			Expect(client.IgnoreNotFound(testEnv.Delete(context.TODO(), roleRequest))).To(Succeed())
		})

		roleRequest.Status.ClusterInfo = []libsveltosv1beta1.ClusterInfo{
			{
				Cluster: corev1.ObjectReference{
					Namespace: clusterNamespace, Name: cluster,
					Kind: ClusterKind, APIVersion: clusterv1.GroupVersion.String(),
				},
				Status: status,
				// hash is a required field
				Hash: []byte(randomString()),
			},
		}
		Expect(testEnv.Status().Update(context.TODO(), roleRequest)).To(Succeed())

		Eventually(func() bool {
			current := &libsveltosv1beta1.RoleRequest{}
			err := testEnv.Get(context.TODO(), types.NamespacedName{Name: roleRequest.Name}, current)
			return err == nil && len(current.Status.ClusterInfo) == 1
		}, timeout, pollingInterval).Should(BeTrue())
	}

	Context("getManagedClusterServiceAccountNamespace", func() {
		getNamespace := func(labels map[string]string) (string, error) {
			return controllers.GetManagedClusterServiceAccountNamespace(context.TODO(), testEnv.Client,
				clusterNamespace, clusterName, libsveltosv1beta1.ClusterTypeCapi, labels)
		}

		It("returns an empty namespace when the HealthCheck was not created by a tenant admin", func() {
			createRoleRequest(randomString(), clusterName, tenantName, libsveltosv1beta1.SveltosStatusProvisioned)

			namespace, err := getNamespace(nil)
			Expect(err).To(BeNil())
			Expect(namespace).To(BeEmpty())
		})

		It("returns an empty namespace when no RoleRequest is deployed for the tenant admin in the cluster", func() {
			namespace, err := getNamespace(getTenantLabels())
			Expect(err).To(BeNil())
			Expect(namespace).To(BeEmpty())
		})

		It("returns the namespace asked by the RoleRequest deployed for the tenant admin in the cluster", func() {
			managedClusterNamespace := randomString()
			createRoleRequest(managedClusterNamespace, clusterName, tenantName, libsveltosv1beta1.SveltosStatusProvisioned)

			Eventually(func() string {
				namespace, err := getNamespace(getTenantLabels())
				Expect(err).To(BeNil())
				return namespace
			}, timeout, pollingInterval).Should(Equal(managedClusterNamespace))
		})

		It("returns an empty namespace when the RoleRequest does not ask for one", func() {
			createRoleRequest("", clusterName, tenantName, libsveltosv1beta1.SveltosStatusProvisioned)

			namespace, err := getNamespace(getTenantLabels())
			Expect(err).To(BeNil())
			Expect(namespace).To(BeEmpty())
		})

		It("ignores RoleRequests failing in the cluster, for another cluster or for another tenant admin", func() {
			createRoleRequest(randomString(), clusterName, tenantName, libsveltosv1beta1.SveltosStatusFailed)
			createRoleRequest(randomString(), randomString(), tenantName, libsveltosv1beta1.SveltosStatusProvisioned)
			createRoleRequest(randomString(), clusterName, randomString(), libsveltosv1beta1.SveltosStatusProvisioned)

			// RoleRequests are read from a cache: give it time to see all of them
			Consistently(func() string {
				namespace, err := getNamespace(getTenantLabels())
				Expect(err).To(BeNil())
				return namespace
			}, "5s", pollingInterval).Should(BeEmpty())
		})
	})

	Context("getHealthCheckToDeploy: HealthCheck deployed in a pull mode cluster", func() {
		It("copies the labels of the tenant admin and sets the namespace of the ServiceAccount", func() {
			managedClusterNamespace := randomString()
			healthCheck := &libsveltosv1beta1.HealthCheck{
				ObjectMeta: metav1.ObjectMeta{Name: randomString(), Labels: getTenantLabels()},
			}

			toDeploy := controllers.GetHealthCheckToDeploy(healthCheck, managedClusterNamespace)
			Expect(toDeploy.Labels).To(Equal(getTenantLabels()))
			Expect(toDeploy.Annotations).To(HaveKeyWithValue(
				libsveltosv1beta1.ManagedClusterServiceAccountNamespaceAnnotation, managedClusterNamespace))
			Expect(toDeploy.Annotations).To(HaveKey(libsveltosv1beta1.DeployedBySveltosAnnotation))
		})

		It("does not set the annotation when no RoleRequest chose a namespace, and does not copy the one of the tenant admin",
			func() {
				healthCheck := &libsveltosv1beta1.HealthCheck{
					ObjectMeta: metav1.ObjectMeta{
						Name: randomString(), Labels: getTenantLabels(),
						Annotations: map[string]string{
							libsveltosv1beta1.ManagedClusterServiceAccountNamespaceAnnotation: randomString(),
						},
					},
				}

				toDeploy := controllers.GetHealthCheckToDeploy(healthCheck, "")
				Expect(toDeploy.Annotations).ToNot(HaveKey(libsveltosv1beta1.ManagedClusterServiceAccountNamespaceAnnotation))
			})
	})

	Context("deployHealthChecks", func() {
		// deploy creates a tenant admin HealthCheck in testEnv (management and managed cluster at once) with
		// the annotation set to forgedNamespace, and a ClusterHealthCheck referencing it
		deploy := func(forgedNamespace string) (*libsveltosv1beta1.HealthCheck, *libsveltosv1beta1.ClusterHealthCheck) {
			healthCheck := &libsveltosv1beta1.HealthCheck{
				ObjectMeta: metav1.ObjectMeta{
					Name:   randomString(),
					Labels: getTenantLabels(),
					Annotations: map[string]string{
						libsveltosv1beta1.ManagedClusterServiceAccountNamespaceAnnotation: forgedNamespace,
					},
				},
				Spec: libsveltosv1beta1.HealthCheckSpec{
					ResourceSelectors: []libsveltosv1beta1.ResourceSelector{
						{Kind: randomString(), Group: randomString(), Version: randomString()},
					},
					EvaluateHealth: randomString(),
				},
			}
			Expect(testEnv.Create(context.TODO(), healthCheck)).To(Succeed())
			Expect(waitForObject(context.TODO(), testEnv.Client, healthCheck)).To(Succeed())
			DeferCleanup(func() {
				Expect(client.IgnoreNotFound(testEnv.Delete(context.TODO(), healthCheck))).To(Succeed())
			})

			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: clusterNamespace}}
			Expect(testEnv.Create(context.TODO(), ns)).To(Succeed())
			Expect(waitForObject(context.TODO(), testEnv.Client, ns)).To(Succeed())

			cluster := &clusterv1.Cluster{ObjectMeta: metav1.ObjectMeta{Namespace: clusterNamespace, Name: clusterName}}
			Expect(testEnv.Create(context.TODO(), cluster)).To(Succeed())
			Expect(waitForObject(context.TODO(), testEnv.Client, cluster)).To(Succeed())
			createSecretWithKubeconfig(clusterNamespace, clusterName)

			chc := &libsveltosv1beta1.ClusterHealthCheck{
				ObjectMeta: metav1.ObjectMeta{Name: randomString()},
				Spec: libsveltosv1beta1.ClusterHealthCheckSpec{
					LivenessChecks: []libsveltosv1beta1.LivenessCheck{
						{
							Name: randomString(),
							Type: libsveltosv1beta1.LivenessTypeHealthCheck,
							LivenessSourceRef: &corev1.ObjectReference{
								APIVersion: libsveltosv1beta1.GroupVersion.String(),
								Kind:       libsveltosv1beta1.HealthCheckKind,
								Name:       healthCheck.Name,
							},
						},
					},
					Notifications: []libsveltosv1beta1.Notification{
						{Name: randomString(), Type: libsveltosv1beta1.NotificationTypeKubernetesEvent},
					},
				},
			}
			Expect(testEnv.Create(context.TODO(), chc)).To(Succeed())
			Expect(waitForObject(context.TODO(), testEnv.Client, chc)).To(Succeed())
			Expect(addTypeInformationToObject(scheme, chc)).To(Succeed())

			return healthCheck, chc
		}

		deployHealthChecks := func(chc *libsveltosv1beta1.ClusterHealthCheck) error {
			logger := textlogger.NewLogger(textlogger.NewConfig(textlogger.Verbosity(1)))
			return controllers.DeployHealthChecks(context.TODO(), testEnv.Client, clusterNamespace, clusterName,
				libsveltosv1beta1.ClusterTypeCapi, chc, deployer.Options{}, logger)
		}

		It("sets the namespace chosen by the RoleRequest, whatever the tenant admin put in the annotation", func() {
			managedClusterNamespace := randomString()
			healthCheck, chc := deploy(randomString())
			createRoleRequest(managedClusterNamespace, clusterName, tenantName, libsveltosv1beta1.SveltosStatusProvisioned)

			Eventually(func() bool {
				if err := deployHealthChecks(chc); err != nil {
					return false
				}
				current := &libsveltosv1beta1.HealthCheck{}
				if err := testEnv.Get(context.TODO(), types.NamespacedName{Name: healthCheck.Name}, current); err != nil {
					return false
				}
				return current.Annotations[libsveltosv1beta1.ManagedClusterServiceAccountNamespaceAnnotation] ==
					managedClusterNamespace
			}, timeout, pollingInterval).Should(BeTrue())

			current := &libsveltosv1beta1.HealthCheck{}
			Expect(testEnv.Get(context.TODO(), types.NamespacedName{Name: healthCheck.Name}, current)).To(Succeed())
			Expect(current.Labels).To(Equal(getTenantLabels()))
		})

		It("removes the annotation set by the tenant admin when no RoleRequest chose a namespace", func() {
			healthCheck, chc := deploy(randomString())

			Expect(deployHealthChecks(chc)).To(Succeed())

			Eventually(func() bool {
				current := &libsveltosv1beta1.HealthCheck{}
				if err := testEnv.Get(context.TODO(), types.NamespacedName{Name: healthCheck.Name}, current); err != nil {
					return false
				}
				_, hasAnnotation := current.Annotations[libsveltosv1beta1.ManagedClusterServiceAccountNamespaceAnnotation]
				_, deployedBySveltos := current.Annotations[libsveltosv1beta1.DeployedBySveltosAnnotation]
				return !hasAnnotation && deployedBySveltos
			}, timeout, pollingInterval).Should(BeTrue())
		})
	})
})
