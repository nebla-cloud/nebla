# Nebla Go SDK

Go client for the [Nebla](https://github.com/nebla-cloud/nebla) panel API.
It covers every operation a project API token can call: the catalog, SSH keys,
servers, backups, volumes, snapshots, private networks, firewalls, floating IPs,
primary IPs and actions.

Full guide: [nebla.dev/docs/sdk](https://nebla.dev/docs/sdk). API reference:
[pkg.go.dev](https://pkg.go.dev/github.com/nebla-cloud/nebla/sdk/nebla).
Runnable examples for each service are in [`nebla/example_test.go`](nebla/example_test.go).

## Install

```sh
go get github.com/nebla-cloud/nebla/sdk/nebla
```

The import path is `github.com/nebla-cloud/nebla/sdk/nebla`. The SDK needs Go
1.27 or later.

## Quick start

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/nebla-cloud/nebla/sdk/nebla"
)

func main() {
	ctx := context.Background()
	c := nebla.NewClient(
		nebla.WithEndpoint("https://panel.example"),
		nebla.WithToken(os.Getenv("NEBLA_TOKEN")),
	)

	res, err := c.Servers.Create(ctx, nebla.ServerCreateOpts{
		Name:       "web-1",
		ServerType: "small",
		Image:      "ubuntu-24.04",
		Location:   "lon1",
		SSHKeys:    []string{"deploy"},
	})
	if err != nil {
		log.Fatal(err)
	}
	err = c.Actions.WaitFor(ctx, append([]nebla.Action{res.Action}, res.NextActions...), nebla.OnProgress(func(a nebla.Action) {
		fmt.Printf("%s: %d%%\n", a.Command, a.Progress)
	}))
	if err != nil {
		var ae *nebla.ActionError
		if errors.As(err, &ae) {
			log.Fatalf("action %d failed: %s", ae.Action.ID, ae.Message)
		}
		log.Fatal(err)
	}

	servers, err := c.Servers.All(ctx, nebla.ServerListOpts{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("servers:", len(servers))

	if _, err := c.Servers.GetByName(ctx, "missing"); errors.Is(err, nebla.ErrNotFound) {
		fmt.Println("no server named missing")
	}
}
```

## Services

The client has one field per resource. Every method takes a `context.Context`
first.

| Field | Methods |
| --- | --- |
| `Locations` | `List`, `All`, `Get`, `GetByName` |
| `ServerTypes` | `List`, `All`, `Get`, `GetByName` |
| `Images` | `List`, `All`, `Get`, `GetByName` |
| `SSHKeys` | `List`, `All`, `Get`, `GetByName`, `Create`, `Update`, `Delete` |
| `Servers` | `List`, `All`, `Get`, `GetByName`, `Create`, `Update`, `Delete`, `Actions`, `AllActions`, `PowerOn`, `PowerOff`, `Shutdown`, `Reboot`, `Reset`, `ResetPassword`, `Rebuild`, `RebuildWithPassword`, `ChangeType`, `RestoreBackup`, `AttachToNetwork`, `DetachFromNetwork`, `RequestConsole`, `Metrics` |
| `Backups` | `List`, `Get`, `Create`, `Delete` |
| `Volumes` | `List`, `All`, `Get`, `GetByName`, `Create`, `Update`, `Delete`, `Actions`, `AllActions`, `Attach`, `Detach`, `Resize` |
| `Snapshots` | `List`, `All`, `Get`, `GetByName`, `Create`, `Import`, `Update`, `Delete`, `Actions`, `AllActions` |
| `Networks` | `List`, `All`, `Get`, `GetByName`, `Create`, `Update`, `Delete`, `Actions`, `AllActions` |
| `PlacementGroups` | `List`, `All`, `Get`, `GetByName`, `Create`, `Update`, `Delete` |
| `Firewalls` | `List`, `All`, `Get`, `GetByName`, `Create`, `Update`, `Delete`, `Actions`, `AllActions`, `SetRules`, `ApplyToResources`, `RemoveFromResources` |
| `FloatingIPs` | `List`, `All`, `Get`, `GetByName`, `Create`, `Update`, `Delete`, `Actions`, `AllActions`, `Assign`, `Unassign` |
| `PrimaryIPs` | `List`, `All`, `Get`, `GetByName`, `Create`, `Update`, `Delete`, `Actions`, `AllActions`, `Assign`, `Unassign` |
| `Actions` | `List`, `All`, `Get`, `Wait`, `WaitFor` |

`Get` takes a numeric ID. `GetByName` returns the exact match or an error that
matches `nebla.ErrNotFound`. Fields in options that point at another resource,
such as `ServerType`, `Image`, `Location`, `SSHKeys`, `Server` or `Network`,
take an ID or a name as a string.

## Actions

Changes run in the background. Calls that start one return an `Action` (or
several), and the `Actions` service waits for them:

```go
a, err := c.Servers.Reboot(ctx, id)
if err != nil {
	return err
}
final, err := c.Actions.Wait(ctx, *a)
```

`WaitFor` waits for a list of actions in order and stops at the first that
fails. The poll interval starts at 1 second and grows to 5 seconds.
`PollInterval(d)` fixes it, and `OnProgress(fn)` is called with each polled
state. Waiting stops when the context is done, so use `context.WithTimeout` to
bound it.

Creating a server returns `Action` and `NextActions`; wait for all of them
before you use the server. Firewall `Create`, `Delete`, `SetRules`,
`ApplyToResources` and `RemoveFromResources` return one action per server they
touch.

## Updates

Update options use pointer fields, and a nil field is left as it is. Use
`nebla.Ptr` for literals:

```go
c.Servers.Update(ctx, id, nebla.ServerUpdateOpts{
	Name:       nebla.Ptr("web-1-old"),
	Protection: &nebla.ServerProtectionOpts{Delete: nebla.Ptr(true)},
})
```

`Labels` replaces the whole set. A pointer to an empty map clears every label:
`Labels: &map[string]string{}`.

## JSON

Public types marshal to the API's JSON shape (same field names and nulls), so
`json.Marshal` of a `Server` prints what the API returned.

## Pagination

Each listable resource has `List`, which returns one page and its `Meta`, and
`All`, which fetches every page:

```go
page, meta, err := c.Servers.List(ctx, nebla.ServerListOpts{
	ListOpts: nebla.ListOpts{Page: 2, PerPage: 25},
})
fmt.Println(len(page), meta.TotalEntries)
```

`All` requests 50 items per page and stops at an empty or short page, or once
it has the total the API reported. List options also take filters such as
`Name`, `LabelSelector` (`role=web,env!=prod`) and `Status`. Backups are not
paginated, so `Backups.List` returns them all.

## Errors

API errors are returned as `*nebla.Error`, with `StatusCode`, `Code` and
`Message` fields. Check them with:

- `errors.Is(err, nebla.ErrNotFound)`, which matches any error with that code.
  There is an `Err…` sentinel and a `Code…` constant for every code the API
  sends; `nebla.KnownCodes()` lists them.
- `nebla.IsCode(err, nebla.CodeUniquenessError, nebla.CodeNameTaken)`, which
  matches one of several codes.

An action that finishes with status `error` makes `WaitFor` and `Wait` return
a `*nebla.ActionError`, which carries the `Action` and its failure `Code` and
`Message`. Use `errors.As` to read it. `errors.Is` and `IsCode` work on it too.

Some codes you are likely to handle:

| Code | When |
| --- | --- |
| `not_found` | The ID or name doesn't exist in the project. |
| `forbidden` | The token is read-only. |
| `locked` | Another action is running on the resource. Wait and retry. |
| `protected` | Delete or rebuild protection is on. |
| `quota_exceeded` | The project's quota doesn't allow it. |
| `uniqueness_error` | The name is already used in the project. Firewalls send `name_taken`. |
| `rate_limit_exceeded` | The token made too many requests. The client retries these. |

## Retries

By default the client makes up to 5 attempts with exponential backoff, starting
at 500ms and capped at 5s. It retries:

- any method on HTTP 429, honouring `Retry-After` up to one minute;
- GET requests on HTTP 502, 503 and 504, and on transport errors.

Request bodies are buffered, so a retried request sends the same bytes. To
change the policy, pass `WithRetry`. A `MaxAttempts` of 1 or less disables
retries, and zero delays use the defaults:

```go
c := nebla.NewClient(
	nebla.WithEndpoint("https://panel.example"),
	nebla.WithToken(token),
	nebla.WithRetry(nebla.RetryPolicy{MaxAttempts: 1}),
)
```

## Configuration

- `WithEndpoint` sets the panel URL, for example `https://panel.example`.
  A trailing slash or a `/v1` suffix is accepted.
- `WithToken` sets the API token. Create one on the project's API tokens page.
- `WithUserAgent` adds a prefix to the User-Agent header. The header always ends
  with `nebla-go/<version>`.
- `WithHTTPClient` replaces the `*http.Client` used for requests, for example to
  set a timeout, a proxy or custom TLS roots. The retry policy wraps its
  transport.
- `WithRetry` sets the retry policy.

A `Client` is safe to use from several goroutines.

## Testing

Point `WithEndpoint` at an `httptest.Server` to test code that uses the SDK
without a panel:

```go
srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	fmt.Fprint(w, `{"ssh_keys":[{"id":1,"name":"laptop"}],"meta":{"pagination":{"page":1,"per_page":50,"total_entries":1}}}`)
}))
defer srv.Close()

c := nebla.NewClient(nebla.WithEndpoint(srv.URL), nebla.WithToken("test"))
keys, _ := c.SSHKeys.All(ctx)
```

## Versioning

The SDK shares the panel's version numbers: `sdk/vX.Y.Z` is tagged together
with panel `vX.Y.Z`. An SDK version supports that panel version and its later
patch releases. `nebla.Version` is the SDK version.

## License

Apache License 2.0. See [LICENSE](LICENSE).
