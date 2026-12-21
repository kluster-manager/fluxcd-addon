/*
Copyright AppsCode Inc. and Contributors.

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

package manager

import (
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"open-cluster-management.io/addon-framework/pkg/addonfactory"
	"open-cluster-management.io/api/addon/v1alpha1"
	clusterv1 "open-cluster-management.io/api/cluster/v1"
)

// renderManifests renders the embedded flux2 chart the way the addon manager
// does for a cluster without a FluxCDConfig, plus the given value overrides.
func renderManifests(t *testing.T, overrides addonfactory.Values) []runtime.Object {
	t.Helper()
	agent, err := addonfactory.NewAgentAddonFactory(AddonName, FS, AgentManifestsDir).
		WithGetValuesFuncs(GetConfigValues(nil), func(*clusterv1.ManagedCluster, *v1alpha1.ManagedClusterAddOn) (addonfactory.Values, error) {
			return overrides, nil
		}).
		WithAgentInstallNamespace(func(*v1alpha1.ManagedClusterAddOn) (string, error) { return AgentInstallNamespace, nil }).
		BuildHelmAgentAddon()
	if err != nil {
		t.Fatal(err)
	}
	objs, err := agent.Manifests(
		&clusterv1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: "c1"}},
		&v1alpha1.ManagedClusterAddOn{ObjectMeta: metav1.ObjectMeta{Name: AddonName, Namespace: "c1"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	return objs
}

type kustomizeObjects struct {
	deployment, serviceAccount, crd bool
	// jobs lists the Jobs that run as the kustomize-controller ServiceAccount.
	jobs []string
	// bindings lists the ClusterRoleBindings that name the kustomize-controller ServiceAccount.
	bindings []string
	// helmBindings lists the ClusterRoleBindings that name the helm-controller ServiceAccount.
	helmBindings []string
}

func findKustomizeObjects(t *testing.T, objs []runtime.Object) kustomizeObjects {
	t.Helper()
	var out kustomizeObjects
	for _, obj := range objs {
		kind := obj.GetObjectKind().GroupVersionKind().Kind
		m, err := meta.Accessor(obj)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case kind == "Deployment" && m.GetName() == "kustomize-controller":
			out.deployment = true
		case kind == "ServiceAccount" && m.GetName() == "kustomize-controller":
			out.serviceAccount = true
		case kind == "CustomResourceDefinition" && m.GetName() == "kustomizations.kustomize.toolkit.fluxcd.io":
			out.crd = true
		case kind == "Job":
			job, ok := obj.(*batchv1.Job)
			if !ok {
				t.Fatalf("Job %s decoded as %T", m.GetName(), obj)
			}
			if job.Spec.Template.Spec.ServiceAccountName == "kustomize-controller" {
				out.jobs = append(out.jobs, job.Name)
			}
		case kind == "ClusterRoleBinding":
			crb, ok := obj.(*rbacv1.ClusterRoleBinding)
			if !ok {
				t.Fatalf("ClusterRoleBinding %s decoded as %T", m.GetName(), obj)
			}
			if crb.RoleRef.Name == "crd-controller" {
				continue // upstream binds every Flux controller name to the Flux CRD role
			}
			for _, s := range crb.Subjects {
				switch s.Name {
				case "kustomize-controller":
					out.bindings = append(out.bindings, crb.Name)
				case "helm-controller":
					out.helmBindings = append(out.helmBindings, crb.Name)
				}
			}
		}
	}
	return out
}

func TestKustomizeControllerOffByDefault(t *testing.T) {
	for name, overrides := range map[string]addonfactory.Values{
		"default":      {},
		"multitenancy": {"multitenancy": map[string]any{"enabled": true, "privileged": false}},
		"crd migration": {
			"multitenancy": map[string]any{"enabled": true, "privileged": false},
			"crds":         map[string]any{"migration": map[string]any{"enabled": true}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := findKustomizeObjects(t, renderManifests(t, overrides))
			if got.deployment || got.serviceAccount || got.crd {
				t.Errorf("kustomize-controller rendered: deployment=%v serviceAccount=%v crd=%v", got.deployment, got.serviceAccount, got.crd)
			}
			if len(got.jobs) != 0 {
				t.Errorf("Jobs still run as the kustomize-controller ServiceAccount: %v", got.jobs)
			}
			if len(got.bindings) != 0 {
				t.Errorf("ClusterRoleBindings still name the kustomize-controller ServiceAccount: %v", got.bindings)
			}
			if len(got.helmBindings) != 1 {
				t.Errorf("want helm-controller in one reconciler ClusterRoleBinding, got %v", got.helmBindings)
			}
		})
	}
}

func TestKustomizeControllerCanBeEnabled(t *testing.T) {
	got := findKustomizeObjects(t, renderManifests(t, addonfactory.Values{
		"kustomizeController": map[string]any{"create": true},
	}))
	if !got.deployment || !got.serviceAccount || !got.crd {
		t.Errorf("kustomize-controller not rendered: deployment=%v serviceAccount=%v crd=%v", got.deployment, got.serviceAccount, got.crd)
	}
	if len(got.bindings) != 1 || got.bindings[0] != "cluster-reconciler" {
		t.Errorf("want kustomize-controller in cluster-reconciler, got %v", got.bindings)
	}
}
