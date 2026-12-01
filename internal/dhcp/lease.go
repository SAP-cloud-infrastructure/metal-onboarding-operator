// SPDX-FileCopyrightText: 2026 SAP SE or an SAP affiliate company and metal-onboarding-operator contributors
// SPDX-License-Identifier: Apache-2.0

// Package dhcp re-exports the metaldhcp API types used by moo.
// All types here are owned by github.com/SAP-cloud-infrastructure/metaldhcp.
package dhcp

import (
	metaldhcpv1alpha1 "github.com/SAP-cloud-infrastructure/metaldhcp/api/v1alpha1"
)

// Re-export types and scheme helpers so controller code can import this
// package without depending directly on metaldhcp's module path.

type (
	Lease     = metaldhcpv1alpha1.Lease
	LeaseList = metaldhcpv1alpha1.LeaseList
	LeaseSpec = metaldhcpv1alpha1.LeaseSpec
)

var AddToScheme = metaldhcpv1alpha1.AddToScheme
