# Implementation status

Plugin `silo.requests.holyarrs` 0.1.0 — capability `holyarrs`
(`request_router.v1`). Last updated 2026-12-05.

## Plan

| Phase | Scope | Status |
| --- | --- | --- |
| 0 Discovery and setup | Inspect Seerr plugin, HolyArrs, SDK, host; record commits; initialize repo; adapt identity | Done |
| 1 MVP | API client, connection test, movie and series fulfillment, HD/4K targets, approval, duplicate handling, status sync, config, manifest, unit tests | Done |
| 2 Advanced routing | Dynamic quality options and validation, per-route overrides | Partly done (see below) |
| 3 Progress reporting | Download correlation and DownloadProgress | Not started (deliberately) |
| 4 User attribution | Delegated HolyArrs identities | Investigated: needs an upstream change |
| 5 Release readiness | Integration tests, docs, CI/CD, platform builds, security review | Partly done; needs a live HolyArrs run and authorization to publish |

Phase 2 status: quality selects are dynamic (`/asks/limit`) and validated at
save and test time, and like every plugin_config field they can be overridden
per Silo route. Pick rules (quality profiles) can be chosen per kind for HD
requests (`movie_pick_rules`, `show_pick_rules`, from `/pick-rules`) and are
sent on the plugin's approval. Not exposed: Pick rules for 4K (HolyArrs
overwrites them; use a 4K quality line with its own rules) and library folders.

## Reference commits

| Repository | Commit |
| --- | --- |
| grtn91/silo-plugins-requests-seerr | `4e96f9a83a009f3a6cc4b988dcc30f115805b73f` |
| HolyArrs/HolyArrs | `e1ad12bd64927a9a381a6673d559e6842ad27d94` (1.3.27) |
| Silo-Server/silo-plugin-sdk | `v0.40.0` / `e768ee6f7e1c563bd186a999dcfde7b21c26b617` |
| Silo-Server/silo-server | `a55887d319d5c4b4dbe60ef228cc435ab18deeaa` (its `main` pins SDK v0.40.0) |

## Architectural decisions

1. **SDK v0.40.0, not v0.19.0.** Matches the host's pin and gives per-target
   wording. No other new SDK feature is used.
2. **Status vocabulary.** The handover's `available` is Silo's `completed`;
   the SDK accepts only `queued|downloading|completed|failed`.
3. **Silo approves; the plugin only approves asks it saw waiting.** HolyArrs'
   approve route also re-approves turned-down asks, so `turned_down` is never
   approved and never reused.
4. **Approval retries on status checks.** A failed approval keeps the target
   queued with its ask id; CheckStatus approves waiting asks (only when
   `auto_approve` is on, after all reads, and only while 15 s of budget
   remain). HolyArrs itself asks for "approve it again" after a slow metadata
   server.
5. **Idempotency rests on HolyArrs' open-ask join.** Re-asking joins the open
   ask, so a retry never duplicates. Ambiguous outcomes (timeouts, 5xx,
   unreadable 2xx) and non-library 409s reconcile through `GET /asks`
   (bounded to 2,000 asks) before reporting failure.
6. **No fabricated ids.** Already-available titles are `completed` without an
   id. A title HolyArrs manages without any ask is `queued` without an id and
   completed by Silo's presence backstop, rather than failed or given a made-up
   id. (The handover asks not to return queued targets with unusable ids; an
   absent id is not polled, which is the honest representation.)
7. **`not_kept` is queued, not failed.** It is fixable in HolyArrs, and
   `failed` is final in Silo.
8. **Approved-but-not-added and `problem` are failed.** They are what HolyArrs
   itself shows as Failed.
9. **404 means deletion only for an authenticated key.** `/auth/me` is checked
   once per connection per CheckStatus.
10. **Concurrency and budgets.** Targets are fulfilled concurrently; writes get
    at most 45 s and two thirds of the host's remaining 60 s budget; reads 10 s;
    an unreachable connection is skipped for the rest of a status pass.
11. **Least privilege.** No `settings`, `manage_library` or admin scope is
    needed. `/settings/asks` and `/downloads` are not called.
12. **Pick rules only where HolyArrs honors them.** HD asks the plugin
    approves itself; configurations where HolyArrs would silently ignore them
    (approval off, an account that auto-approves) are refused, and a request
    already approved elsewhere says the rules were not applied.
13. **Messages are sanitized.** Only HolyArrs' JSON `error` field (one line,
    ≤ 300 characters) or fixed text reaches Silo; `step.text` never does.

## Definition of done — MVP

- [x] The standalone Go plugin builds successfully.
- [x] The plugin registers through the published Silo SDK (v0.40.0).
- [x] The manifest is valid (SDK loader in `main_test.go`, CI `jq` checks).
- [x] Silo can configure a HolyArrs connection (admin form, dynamic options, Validate).
- [x] Authentication can be validated (TestConnection via `/auth/me`).
- [x] Movie requests can be forwarded.
- [x] Series requests can be forwarded (whole series).
- [x] HD and 4K requests are handled independently.
- [x] Silo-approved requests can be approved in HolyArrs.
- [x] Duplicate requests are handled safely.
- [x] Retries do not create unintended duplicate requests.
- [x] HolyArrs request IDs are preserved (also when approval fails).
- [x] Request statuses are synchronized back to Silo.
- [x] Errors are mapped consistently.
- [x] API keys are never exposed in logs (the plugin does not log; tests check messages).
- [x] Unit tests pass (also with `-race`).
- [ ] Integration tests pass against a documented HolyArrs version — the opt-in test exists but has not been run: no isolated HolyArrs test instance was available.
- [x] CI builds all supported platforms (workflow written; cross-compiles verified locally).
- [x] Installation and configuration are documented.
- [x] No Seerr-specific runtime functionality remains.
- [x] No Silo or HolyArrs core modifications are required.

## Test results (2026-12-05, Go 1.26.4, linux/amd64)

```
gofmt -l .                      -> (clean)
go vet ./...                    -> ok
go test ./...                   -> ok (3 packages)
go test -race ./...             -> ok
go test -coverprofile ./...     -> internal/router 93.2%, internal/holyarrs 75.7%
go build (linux/amd64, linux/arm64, darwin/arm64, CGO_ENABLED=0) -> ok
TestLiveHolyArrs                -> skipped (HOLYARRS_TEST_URL / HOLYARRS_TEST_API_KEY unset)
```

`internal/holyarrs` coverage is lower because most client paths are exercised
through the router tests' fake HolyArrs, which counts toward `internal/router`.

## Open items

- Run `TestLiveHolyArrs` and a manual end-to-end request against an isolated
  HolyArrs instance; record the version here.
- Phase 3: decide whether `/downloads/view` can be correlated with asks exactly
  (title, 4K vs plain copy, seasons) or whether an upstream per-ask summary is
  needed. Keep `reports_download_progress` off until then.
- Season requests (`supports_seasons`): verify HolyArrs' season numbering
  against TMDB's and the "adds only the missing seasons" behaviour first.
- Create the GitHub repository and push, then tag a release — awaiting
  authorization.
