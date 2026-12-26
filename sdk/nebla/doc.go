// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

// Package nebla is the Go SDK for the Nebla panel API; start with NewClient.
//
// A Client signs in with a project API token and has one service per resource:
// Locations, ServerTypes, Images, SSHKeys, Servers, Backups, Volumes, Snapshots,
// Networks, PlacementGroups, Firewalls, FloatingIPs, PrimaryIPs and Actions.
//
//	c := nebla.NewClient(
//		nebla.WithEndpoint("https://panel.example"),
//		nebla.WithToken(os.Getenv("NEBLA_TOKEN")),
//	)
//	servers, err := c.Servers.All(ctx, nebla.ServerListOpts{LabelSelector: "role=web"})
//
// # Lookups
//
// Get takes a numeric ID and GetByName an exact name. Option fields that point
// at another resource, such as ServerCreateOpts.Image or VolumeAttachOpts.Server,
// take an ID or a name as a string.
//
// # Actions
//
// Changes run in the background. Calls that start one return an Action, and
// ActionsService.Wait and ActionsService.WaitFor poll until it finishes. An
// action that fails is returned as an *ActionError.
//
// # Updates
//
// Update options use pointer fields; nil leaves a field as it is. Ptr makes a
// pointer from a literal, and a pointer to an empty map clears every label.
//
// # JSON
//
// Public types marshal to the API's JSON shape: the same field names and the same
// nulls, so json.Marshal of a Server prints what the API returned.
//
// # Pagination
//
// List returns one page and its Meta; All fetches every page.
//
// # Errors
//
// API errors are *Error values with a StatusCode, Code and Message. Match them
// with errors.Is against a sentinel such as ErrNotFound, or with IsCode.
//
// # Retries
//
// The client retries 429 responses for any method, and 502, 503, 504 and
// transport errors for GET, with exponential backoff. WithRetry changes the
// policy.
package nebla
