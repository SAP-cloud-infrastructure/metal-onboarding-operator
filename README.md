<!--
SPDX-FileCopyrightText: 2026 SAP SE or an SAP affiliate company and metal-onboarding-operator contributors
SPDX-License-Identifier: Apache-2.0
-->

# metal-onboarding-operator

A Kubernetes operator that automates bare-metal server onboarding by watching DHCP Lease CRs
and creating BMC resources for newly discovered servers.

## Description

`metal-onboarding-operator` reconciles `dhcp.metal.ironcore.dev/v1alpha1` Lease CRs (emitted by the
MetalDHCP server when a server PXE-boots) against a static server inventory held in `MetalCluster`
CRs.  For each new Lease the controller:

1. Probes the BMC via Redfish to retrieve the chassis serial number.
2. Looks up the server in the `MetalCluster` inventory by serial (falling back to MAC address).
3. Creates a `metal-operator` `BMC` CR and a `BMCUserSet` CR, labelled with the inventory data.
4. Annotates the `BMC` CR with `onboarding.metal.ironcore.dev/bootstrap=true` to hand off to
   `metal-maintenance-operator` for the remaining provisioning phases.

## Getting Started

### Prerequisites
- go version v1.24.6+
- docker version 17.03+.
- kubectl version v1.11.3+.
- Access to a Kubernetes v1.11.3+ cluster.

### To Deploy on the cluster
**Build and push your image to the location specified by `IMG`:**

```sh
make docker-build docker-push IMG=<some-registry>/metal-onboarding-operator:tag
```

**NOTE:** This image ought to be published in the personal registry you specified.
And it is required to have access to pull the image from the working environment.
Make sure you have the proper permission to the registry if the above commands don’t work.

**Install the CRDs into the cluster:**

```sh
make install
```

**Deploy the Manager to the cluster with the image specified by `IMG`:**

```sh
make deploy IMG=<some-registry>/metal-onboarding-operator:tag
```

> **NOTE**: If you encounter RBAC errors, you may need to grant yourself cluster-admin
privileges or be logged in as admin.

**Create instances of your solution**
You can apply the samples (examples) from the config/sample:

```sh
kubectl apply -k config/samples/
```

>**NOTE**: Ensure that the samples has default values to test it out.

### To Uninstall
**Delete the instances (CRs) from the cluster:**

```sh
kubectl delete -k config/samples/
```

**Delete the APIs(CRDs) from the cluster:**

```sh
make uninstall
```

**UnDeploy the controller from the cluster:**

```sh
make undeploy
```

## Project Distribution

Following the options to release and provide this solution to the users.

### By providing a bundle with all YAML files

1. Build the installer for the image built and published in the registry:

```sh
make build-installer IMG=<some-registry>/metal-onboarding-operator:tag
```

**NOTE:** The makefile target mentioned above generates an 'install.yaml'
file in the dist directory. This file contains all the resources built
with Kustomize, which are necessary to install this project without its
dependencies.

2. Using the installer

Users can just run 'kubectl apply -f <URL for YAML BUNDLE>' to install
the project, i.e.:

```sh
kubectl apply -f https://raw.githubusercontent.com/<org>/metal-onboarding-operator/<tag or branch>/dist/install.yaml
```

### By providing a Helm Chart

1. Build the chart using the optional helm plugin

```sh
kubebuilder edit --plugins=helm/v2-alpha
```

2. See that a chart was generated under 'dist/chart', and users
can obtain this solution from there.

**NOTE:** If you change the project, you need to update the Helm Chart
using the same command above to sync the latest changes. Furthermore,
if you create webhooks, you need to use the above command with
the '--force' flag and manually ensure that any custom configuration
previously added to 'dist/chart/values.yaml' or 'dist/chart/manager/manager.yaml'
is manually re-applied afterwards.

## Contributing

We welcome contributions via GitHub pull requests.

1. Fork the repository and create a feature branch off `main`.
2. Make your changes, run `make lint-fix test` locally, and ensure all tests pass.
3. Open a pull request against `main` — the CI pipeline will run linting, unit tests, and e2e tests.
4. Address review feedback; a maintainer will merge once approved.

Please follow the existing code style (enforced by `golangci-lint`) and adhere to the
[Kubebuilder API conventions](https://book.kubebuilder.io/reference/good-practices.html).
For significant changes, open an issue first to discuss the approach.

**NOTE:** Run `make help` for more information on all potential `make` targets

More information can be found via the [Kubebuilder Documentation](https://book.kubebuilder.io/introduction.html)
