# netweather — Classifier

> The rule table that decides what a response *means*. This is the difference between a useful monitor and a machine that cries wolf.
>
> Read `DESIGN.md` §2–§3 first.

---

## 1. Contract

```text
classify(target, response) -> (state, confidence, reason)
```

- **Deterministic.** Same input, same output. No network calls inside the classifier.
- **Total.** Every response maps to a state. No `nil`, no "unknown error."
- **Explainable.** `reason` is a human sentence shown in the target drawer.
- **Testable offline.** Inputs are recorded fixtures (§13). The classifier never touches the network.

The classifier does **not** decide `DOWN` vs `BLOCKED` on its own authority — it emits a candidate state. Confirmation (§7.4 of `DESIGN.md`) promotes candidates over multiple probes.

---

## 2. Precedence

Order is load-bearing. Applying these out of order is the most common way to build a monitor that lies.

```text
1. Transport failure        -> error class            (§3)
2. CloudFront error page    -> BLOCKED                (§5.2)
3. Challenge signature      -> BLOCKED                (§6)
4. Status in expected set   -> UP / UP_REACHABILITY / DEGRADED   (§5, §7)
5. Config-error statuses    -> CONFIG_ERROR, not DOWN (§5.2)
6. Rate limit / legal       -> BLOCKED                (§5.3)
7. Origin 5xx               -> DOWN                   (§5.2)
8. Fallback                 -> DEGRADED, low confidence
```

Why challenge before status: a WAF commonly returns `503` or `403`. If the config expects `[200, 503]`, checking status first would mark a bot-wall as healthy. If the config expects `[200]`, checking 5xx first would mark it as an outage. Both are wrong.

### 2.1 Vantage precedence

Classification runs **per vantage**, and the results are combined afterwards:

- Only the `primary` vantage may produce `DOWN`.
- A corroborating vantage that disagrees produces `REGIONAL` — never `DOWN`, never `UP`.
- `BLOCKED` from any vantage is `BLOCKED`: it is evidence about that path, not about the service.
- Never average or merge latencies across vantages.

A lone failure from a corroborating vantage is not even a signal. Tor exits are blocklisted widely enough that a failure there is the expected outcome, not news.

### 2.2 Per-vantage measurability

Maintenance refreshes measurability for every enabled vantage, not just
`local`. The rolling window is the seven-day `rollup_5m` data with at least ten
samples, and the threshold is the same 80% bar.

- A target whose `BLOCKED` share is above 80% on vantage V is unmeasurable on V
  only. When the share falls back to 80% or below the vantage returns to `ok`;
  other vantages are untouched.
- Corroboration: if another enabled vantage A has a confirmed `UP` or
  `UP_REACHABILITY` state and vantage B's `BLOCKED` share is above 80%, B
  becomes unmeasurable. B also becomes unmeasurable when it is steadily timing
  out, meaning its down share over the window is above 80% and its current
  state or latest probe names a transport timeout. A's state and measurability
  never change. A lone failure or a short streak is not evidence: the
  seven-day bar and the ten-sample floor apply to B.
- `rollup_5m` has no timeout counter. Timeout share is the rollup's `down`
  share, qualified by the latest probe's `error_class` (or, after the 72-hour
  raw prune, `target_state.last_error`) naming `http_timeout`, `tcp_timeout`,
  `tls_timeout`, `dns_timeout`, `doh_timeout`, `dot_timeout`, or
  `quic_timeout`. No migration or new rollup column is involved.

Reasons are short and name the share and source, for example
`blocked share 0.96 from tor-us over 7d while local is up` or
`timeout share 1.00 from local while tor-de is up`. A wall on the primary alone
is `blocked share 0.96 from local over 7d`.

The primary is deliberately more conservative. When `local` is `DOWN` or
timing out and another vantage is up, disagreement is a path problem, not a
global outage, so the product language stays `REGIONAL`. `local` becomes
unmeasurable only when the failure looks like a wall or a stall and has met the
same seven-day / ten-sample / 80% bar:

- wall: `BLOCKED` share above 80%; or
- stall: a timeout after a completed TLS handshake with no first byte
  (`http_timeout` at the `http` stage) with a high timeout/down share.

A clean connect timeout (`tcp_timeout`, a dial timeout) is not a stall. It does
not flip the primary to unmeasurable even when it has many samples, because a
fresh path failure is an outage signal, not proof that the target cannot be
measured. The confirmed state may still be `DOWN`; the board's `REGIONAL`
wording follows in a later PR.

There is no separate `TOR_HOSTILE` state: `unmeasurable` plus
`measurability_reason` carries the answer. Probing does not stop for an
unmeasurable vantage: the seven-day window has to see the wall lift. Probes
continue at the configured interval; a later change may floor the cadence for
corroborating unmeasurable vantages.

---

## 3. Transport error classes

### 3.1 DNS

| Class | Condition | Candidate state | Notes |
|---|---|---|---|
| `dns_nxdomain` | RCODE 3 | DOWN | **Implemented.** Must be corroborated (§3.2) |
| `dns_nodata` | RCODE 0, 0 answers, no authoritative NS/SOA | DOWN | **Implemented.** Name exists but has no A/AAAA and the answerer is not a zone authority |
| `dns_servfail` | RCODE 2 | DOWN | **Implemented.** The wire client reads the RCODE instead of collapsing it |
| `dns_refused` | RCODE 5 | DOWN | **Implemented.** The resolver answered, so the path works |
| `dns_timeout` | no response in the target timeout | DOWN | **Implemented.** Default 5s total; one retry on timeout shares that window. `UNMEASURABLE` instead while the `port53` self-check reports this vantage's egress port 53 blocked, or while the `resolve` self-check or the reference guard reports the monitor path failing |
| `dns_divergence` | answer outside that resolver's own baseline | **DNS_ANOMALY**; `TAMPER` only with a second signal | **Implemented** for address sets and RCODEs; see §3.2 |

The port-53 gate is a narrow, honest exception: a timeout or transport error while our own `:53` is unreachable measures the vantage, not the destination. It never applies to `dns_nxdomain`, `dns_nodata`, `dns_servfail`, or `dns_refused`, because those are answers rather than silence. A resolver that replied has proven the path works.

The instrument speaks DNS on the wire rather than through `net.Resolver`, because the standard resolver collapses SERVFAIL, REFUSED, and NOERROR-with-no-answers into opaque errors, and those RCODEs are the difference between "the name is gone" and "the resolver declined". A truncated UDP answer is retried over TCP with the two-byte length framing, so a large answer is not misread as NODATA.

An authoritative NOERROR answer that carries NS or SOA records but no A/AAAA is **not** NODATA: it is the normal response at a zone apex, where the server has a delegation and SOA rather than an address. Country, network and root-reference anchors query authoritative servers at their own apex, so counting this as DOWN would label most of the DNS fleet as an outage. The wire client requires the AA bit: a recursive resolver's cached NODATA reply also carries an SOA, but it says nothing about the zone's health and still maps to `dns_nodata`. An authoritative apex answer is recorded as `UP_REACHABILITY` with reason "authoritative answer (zone served)"; SERVFAIL, REFUSED, NXDOMAIN, timeouts and genuine empty answers are unchanged.

### 3.2 DNS divergence — the tamper detector

Three resolvers: local, DoH `1.1.1.1`, DoH `9.9.9.9`. **They are not compared to each other.**

GeoDNS means a CDN target legitimately returns a different edge to each resolver, in each location, at each hour. Cross-resolver comparison therefore flags every large site in the list, continuously — "DoH disagree with each other" is the *normal* case, not an anomaly. The earlier consensus rule (`local != DoH consensus`) was wrong and is removed.

Compare **each resolver against its own baseline for that target**:

```text
baseline(resolver, target) = {
    answer_set:   { A/AAAA seen in the last 7d, capped at 32 },
    asn_set:      { origin ASN per answer },
    cname_suffix: { registrable suffix of the final CNAME, e.g. "cloudfront.net" },
    delegation:   NS set at the parent, from the authoritative query
}
```

Signals, ascending by confidence:

| Signal | Meaning | Strength |
|---|---|---|
| New address inside the baseline `asn_set` and `cname_suffix` | CDN edge rotation — **normal** | ignore |
| New address outside the baseline `asn_set` | New hosting, or interception | weak |
| `SERVFAIL`/`REFUSED` where it answered within 7d | Resolver-side or path-side | medium |
| `NXDOMAIN` where it answered within 7d | Interception or bad delegation | strong |
| Changed NS delegation at the parent | Delegation hijack | strong |
| Different answer from **one** resolver only | Local resolver tampering | strong |

The ladder:

```text
1 strong signal, one resolver                        -> DNS_ANOMALY   (advisory)
1 strong + 1 medium on the same target               -> TAMPER
strong signal on the same target from >= 2 vantages,
  or from 2 distinct resolvers                       -> TAMPER       (high confidence)
```

`DNS_ANOMALY` never colours the board. It appears in the drawer and in a collapsed "DNS observations" strip. A single resolver disagreeing with its own history is usually a resolver upgrade, a CNAME migration, or a bad day at the recursive resolver — and calling that state-level interference is exactly the overclaim that gets a monitor ignored.

`TAMPER` requires the second signal because it is the highest-severity claim the tool can make.

Baselines are per-resolver, per-target, rebuilt on every answer, and reset when `VANTAGE_CHANGED` fires (`DESIGN.md` §7.5).

**Do not** classify `dns_nxdomain` as DOWN when the other resolvers resolve the name. That is divergence, not an outage.

**Implemented:** `internal/dnsdiv` is the pure rule engine and `internal/store` keeps the baselines. A DNS target may declare `resolvers:` (up to four `host:53` entries); the agent asks each one every probe, records each resolver's address set, origin ASNs, and CNAME hosting suffixes for seven days (pruned with the other retention work), and compares each answer only against that resolver's own history:

- `NXDOMAIN` where the resolver answered within the window is **strong**; `NODATA`, `SERVFAIL`, and `REFUSED` are **medium**; a timeout stays path health and is already the classifier's job.
- A successful address that is already in the learned set is normal. A new address is **weak** unless its origin ASN and its hosting suffix are both already in that resolver's baseline, which is CDN edge rotation and is ignored. ASNs are looked up with Cymru only for addresses the resolver has never returned, capped at four per probe so a churny answer cannot become a TXT-query amplifier. The suffix is the last two labels of the CNAME chain: a label, not an eTLD+1, because without a public-suffix list "co.uk" would be wrong and this indicator never claims more than it is.
- A changed NS RRset for the qname is **strong** regardless of the address: the same resolver answered, but the name now resolves through a different zone. The set is queried once per resolver per probe alongside the A answer; it is the parent's delegation as that resolver returns it, which is the honest form of the check without a separate authoritative walk.
- A weak signal is recorded but never carries the ladder on its own.
- A target asked by three or more resolvers where exactly one deviates and the rest are clean treats that signal as strong, which is the "different answer from one resolver only" case.
- The ladder is applied as written: two strong signals, or strong plus medium on the same target, is `TAMPER`; one strong is `DNS_ANOMALY`. A verdict is stored with its detail and resolvers, appears in the drawer as "DNS divergence", and is exposed on the target API. It never changes the tile's state.
- When the primary resolver fails but another one answers, the recorded probe is `UNKNOWN` with `dns_divergence` rather than `DOWN`: our resolver or path is talking, not the name disappearing. When every resolver fails the same way, the normal `DOWN` stands.

Nameserver fallbacks are not resolvers and are not divergence. A country anchor's `nameservers:` list names peers for the same authoritative question, so the agent records one probe and asks a fallback only when the primary fails at the transport. A definitive answer, including NXDOMAIN or SERVFAIL, stops the fallback chain. The probe detail names the server that answered, and the anchor is down only when every attempt fails.

**Implemented:** maintenance resets the DNS baselines when the egress identity changes (`VANTAGE_CHANGED`): the same resolver reached from a different address is a different path, so the old answers are not this vantage's history. Verdicts are kept, because they are what happened rather than a baseline to compare against. The collapsed "DNS observations" strip is implemented on the board: the newest verdicts, collapsed by default, with a failed query stated rather than silent.

### 3.3 TCP

| Class | Condition | Candidate state |
|---|---|---|
| `tcp_refused` | RST on connect | DOWN |
| `tcp_timeout` | no SYN-ACK within timeout | DOWN, or **UNKNOWN** while the egress MTU self-check says the path is below the floor, or **UNMEASURABLE** while the monitor path gate is on |
| `tcp_reset` | RST mid-stream | DOWN |
| `tcp_unreachable` | ICMP unreachable | DOWN |
| `policy_blocked` | destination refused by this monitor's outbound policy | **UNMEASURABLE** |
| `policy_blocked_port` | destination port refused by the outbound policy | **UNMEASURABLE** |

Everything except the two policy classes is DOWN. A policy refusal means the probe never left the host, so it measures the monitor, not the target; calling it DOWN would blame a site for an address the operator did not allow (`THREAT_MODEL.md` T16).

### 3.4 TLS

| Class | Condition | Candidate state |
|---|---|---|
| `tls_handshake` | generic handshake failure | DOWN, or **UNKNOWN** while the egress MTU self-check says the path is below the floor, or **UNMEASURABLE** while the monitor path gate is on |
| `tls_timeout` | handshake did not complete within the probe timeout | DOWN, or **UNKNOWN** while the egress MTU self-check says the path is below the floor, or **UNMEASURABLE** while the monitor path gate is on |
| `tls_cert_expired` | `NotAfter` in the past | DOWN |
| `tls_cert_not_yet_valid` | `NotBefore` in the future | DOWN |
| `tls_cert_mismatch` | SAN does not cover host | DOWN |
| `tls_cert_untrusted` | chain does not validate to system roots (the server answered; an incomplete chain is the common case) | **DEGRADED**, medium confidence |
| `tls_protocol` | no shared version/cipher | DOWN |
| `tls_reset_after_hello` | RST immediately after ClientHello, repeatedly | **BLOCKED_TLS** (low confidence) |
| `tls_issuer_unexpected` | issuer outside learned set (§3.5) | `UNKNOWN` with high confidence, one-time flag; `TAMPER` is a verdict that needs a second signal |

`tls_reset_after_hello` is ambiguous: it is either JA3-based blocking or a middlebox. Only classify as `BLOCKED_TLS` when the same host answers other probe types successfully and the reset is reproducible. Otherwise treat as DOWN.

An untrusted chain means the server answered and completed the handshake, but its certificate does not validate against our trust store. That is a degraded path, not proof the site is down for everyone, so `tls_cert_untrusted` is `DEGRADED` with medium confidence and the reason "tls_cert_untrusted: the site answered but its certificate chain is not trusted from here". `tls_cert_expired`, `tls_cert_mismatch`, and `tls_cert_invalid` keep their existing `DOWN` classification.

### 3.5 Certificate pinning — the right way

**Do not pin the leaf SPKI.** Leaf certificates rotate every 60–90 days, and pinning them produces constant false TAMPER alarms.

Pin the **issuer set** instead:

1. On first success, record `(issuer DN, intermediate SPKI, chain length)`.
2. Maintain a learned set of issuers per target (a target may legitimately rotate between two CAs).
3. Alert `tls_issuer_unexpected` when the issuer validates against system roots **but is not in the target's learned set**.
4. Record leaf changes as informational only.

**Implemented:** steps 2 and 3, plus the chain shape from step 1. `store.ObserveCert` keeps the hash of each issuer DN per target, and records the chain length and the signing intermediate's SPKI hash alongside it. The first issuer is a baseline; a new one is accepted and reported once, which the agent turns into `tls_issuer_unexpected`. The classifier records that as `UNKNOWN` with high confidence and the reason "issuer outside learned set", not as TAMPER: a single unexpected issuer is a signal that needs corroboration, and TAMPER is a verdict rather than a target state. A chain-length or intermediate change under a known issuer is reported as informational (`event=cert_chain_changed`) and never changes a state. The leaf's own SHA-256 fingerprint is recorded per target too (migration `0016`): the first is a baseline and a rotation logs `event=cert_leaf_changed`, informational by design because leaves rotate every 60-90 days.

That rule catches the real threat — a locally trusted CA being used to intercept a specific host — without firing on ordinary renewals. Chain-length changes and validity periods > 398 days are also informational flags.

### 3.6 ICMP and NTP

| Class | Condition | Candidate state |
|---|---|---|
| `icmp_timeout` | no echo reply | DOWN **only** for `icmp`-class targets (anchors, corridors) — **implemented** |
| `icmp_unreachable` | ICMP unreachable / admin prohibited, or a send failure | DOWN — **implemented** |
| `icmp_loss_partial` | 1-4 of 5 replies | `DEGRADED` — **never** DOWN — **implemented** |
| `icmp_unavailable` | no raw socket / missing capability | `UNKNOWN` — visibility failure, not target failure — **implemented** |
| `icmp_config` | unresolvable host or IPv6 destination | `UNKNOWN` via the unclassified path — **implemented** |
| `ntp_timeout` | no reply within the exchange timeout | self-health warning only — **implemented** |
| `ntp_unreachable` | dial/read failure | self-health warning only — **implemented** |
| `ntp_bad_response` | wrong mode, or stratum > 15 | self-health warning only — **implemented** |
| `ntp_denied` | kiss-o'-death (stratum 0) | self-health warning only — **implemented** |
| `ntp_offset` | offset beyond 2s | self-health warning only — **measured, advisory** |

Two hard rules:

1. **ICMP loss is never `DOWN`.** Partial loss is a path-quality signal. It belongs to corridors, not to service targets.
2. **An ICMP timeout on a service target is meaningless.** CDNs, clouds, and banks drop ICMP by policy. Only `icmp`-class targets — ones chosen *because* they answer ICMP — may be classified from it.

NTP never produces a target state at all. It feeds `DESIGN.md` §7.5 self-health and can only warn.

`tcpping` is the portable RTT instrument: it reuses the TCP connect classes above (`tcp_*` on failure, `UP_REACHABILITY` on success) with no raw socket. It is an explicit probe type rather than an automatic fallback from `icmp`, because silently connecting to a guessed port on an anchor would fabricate a measurement. An `icmp` target on a host without raw sockets therefore reports `UNKNOWN` / `icmp_unavailable`, and the operator can choose a `tcpping` anchor instead.

---

### 3.7 HTTP transport

These classes come from the HTTP instrument (`internal/probe`) and are checked
after the TLS classes, because Go wraps TLS failures inside `*url.Error`.

| Class | Condition | Candidate state |
|---|---|---|
| `http_timeout` | response deadline exceeded | DOWN, or **UNKNOWN** while the egress MTU self-check says the path is below the floor, or **UNMEASURABLE** while the monitor path gate is on |
| `http_reset` | connection reset while reading/writing | DOWN, or **UNMEASURABLE** while the monitor path gate is on |
| `http_request` | request could not be constructed (bad URL) | CONFIG_ERROR |
| `http_error` | any other HTTP-layer failure | UNKNOWN |

A redirect budget of 5 that is exhausted is **not** an error class: the
instrument returns the last 3xx so the status table can say "unexpected
redirect", which is more accurate than "network failure".

### 3.8 Monitor path gate

Two facts about the monitor can make a target look dead when it is not. The
`resolve` self check asks the system resolver for several well known names and
fails only when none resolve. The reference guard asks the store whether at
least three reference targets have a state on the direct vantage, at least two
thirds of them are `DOWN`, `UNKNOWN`, or `UNMEASURABLE`, and at least five
`target_state` rows on vantages named `tor` or `tor-*` were refreshed in the
last fifteen minutes with at least half of them up. A missing Tor vantage can
never trigger the guard.

The agent caches the reference guard for 30 seconds and fails open on a read
error. While either signal says the monitor path is failing, these classes
classify `UNMEASURABLE` with high confidence and the reason names the class,
then "monitor path is failing (hostname resolution or the direct vantage), not
the target":

- `http_timeout`
- `http_reset`
- `dns_timeout`
- `dns_error`
- `tcp_timeout`
- `tls_handshake`
- `tls_timeout`
- a DoH timeout

The gate never applies to an answer such as `dns_nxdomain`, `dns_servfail`,
`dns_refused`, or `dns_nodata`, to certificate errors, to a received HTTP
status, or to `tcp_refused`. Those are evidence about the target or proof that
the path works. When the port 53 or MTU gate already applies, its narrower
reason wins.

---

## 4. Response normalization

Before classification:

- Follow redirects up to `max_redirects` (default 5), re-running the private-IP guard on each hop. **Implemented:** `expect.max_redirects` is per target (0-20; zero uses the instrument's 5), and the budget is scoped to that one exchange through the request context, so a shared HTTP instrument cannot leak one target's limit into a concurrent probe. Exhaustion returns the last 3xx, and the guard is the dialer's, so every hop is a guarded connection.
- Record every hop: `(status, location, challenge_signature)`
- Read at most 32 KB of body, decompressed
- Lowercase headers for matching; preserve original for display
- Body matching is case-insensitive on the first 32 KB, on decoded text (not gzip bytes)

If any **hop** in the redirect chain carried a challenge signature, that is a `BLOCKED` — the final page is irrelevant.

---

## 5. HTTP status mapping

### 5.1 Default expected set

```yaml
expect:
  status: [200, 203, 204, 301, 302]   # 3xx only if redirects exhausted
```

A target may also name a range instead of listing every code:

```yaml
expect:
  status_min: 200
  status_max: 399
```

A status admitted by the range **or** the list is accepted; with neither, the default set above applies. The directory loader (`DESIGN.md` §13.2) gives its `sites/*.txt` targets the 200-399 range, because a sector list is a "does it answer" list rather than a per-site contract. `status_min` must be a valid HTTP status and `status_max` must be between it and 599; anything else is a startup error.

**Implemented, partial content:** a target with no content assertion and a status contract that admits `206` is probed with `Range: bytes=0-2047` (`DESIGN.md` §5.2). The expected set gains `206` through `PartialOK`; a named status list without `206`, or any body/header assertion, disables the ranged request. A `206` therefore only ever explains a success the operator asked for, never a failure.

### 5.2 Status table

| Status | Classification | Rationale |
|---|---|---|
| 200–299 | evaluate semantic | |
| 300–399 | follow, up to max | |
| 401 | `BLOCKED` (auth wall) | We are not authenticated; service is fine |
| 403 | `BLOCKED` after challenge and CloudFront checks | Never an outage |
| **404** | **`CONFIG_ERROR`** | Your probe path is wrong. **Not** an outage. |
| 405 | challenge check first; retry with `GET`; then `CONFIG_ERROR` | Often HEAD-only rejection |
| 407 | `CONFIG_ERROR` | Proxy auth |
| 408 | `DOWN` | Origin gave up |
| **410** | **`CONFIG_ERROR`** | Path gone |
| **429** | **`BLOCKED`** | Rate limited. Honour `Retry-After`. |
| **451** | **`BLOCKED`** | Unavailable for legal reasons |
| 500 | `DOWN` | |
| 502 | CloudFront error page first, else `DOWN` | |
| 503 | challenge and CloudFront checks first, else `DOWN` | WAFs love 503 |
| 504 | CloudFront error page first, else `DOWN` | |
| 520–527 | `DOWN` | Cloudflare origin errors (real failures) |
| 530 | `DOWN` | Cloudflare origin DNS failure |
| **999** | **`BLOCKED`** | LinkedIn's non-standard block |
| other 4xx | `CONFIG_ERROR` | |
| other 5xx | `DOWN` | |

`CONFIG_ERROR` is a distinct, visible state — the target renders with a wrench badge and appears in a "config problems" list. It never contributes to health. This single rule eliminates the most common source of false alarms in naive monitors: a 404 on a path that used to exist.

A CloudFront generated error page is the edge refusing this client, not the origin failing for everyone. A 403, 502, 503, or 504 whose `x-cache` header is `Error from cloudfront` is `BLOCKED` with medium confidence and the reason "cloudfront error page (edge refused this client)". The same status without that header keeps its normal mapping, so a genuine origin 503 is still `DOWN`.

### 5.3 Redirect signatures

A redirect target matching any of these means the chain was challenged:

| Pattern | Vendor |
|---|---|
| `/__cf_chl`, `/cdn-cgi/challenge-platform` | Cloudflare |
| `/sorry/`, `google.com/sorry` | Google |
| `/incapsula/` | Imperva |
| `/ddm/`, `captcha-delivery.com` | DataDome |
| `/px/`, `/px/captcha` | PerimeterX / HUMAN |

---

## 6. Challenge signatures

`BLOCKED` requires **at least one** signature. Header match is strong; body match is strong; cookie presence alone is weak and must not be used alone.

The stored state stays `BLOCKED`. The board labels a probe whose detail starts with `challenge:` as **Bot challenge**, with the signature and the date in the tooltip, so a WAF challenge such as HTTP 202 `x-amzn-waf-action` is not read as the site being down. A 403 or 451 that is not a challenge stays **Blocked**.

### 6.1 Headers

| Header / value | Vendor |
|---|---|
| `cf-mitigated: challenge` | Cloudflare |
| `x-amzn-waf-action: challenge` \| `captcha` | AWS WAF |
| `x-amzn-waf-action` with any non-empty value on a 202 | AWS WAF |
| `x-iinfo` present **and** status is not 2xx | Imperva (a bare `x-iinfo` on a 200/206 is normal; a real challenge also has a body/redirect marker or a blocking status) |
| `x-datadome` present | DataDome |
| `x-px-*` present | PerimeterX / HUMAN |
| `x-kpsdk-*` present | Kasada |
| `x-sucuri-block` present | Sucuri |
| `x-vercel-mitigated: challenge` | Vercel |
| `server: AkamaiGHost` **+** status 403 | Akamai |

### 6.2 Body markers

Match case-insensitively in the first 32 KB. AWS WAF answers a blocked request with a 202 or 405 and an integration script; the three AWS markers below are signatures only on those statuses, so an ordinary page that happens to mention them is not a challenge.

| Marker | Vendor |
|---|---|
| `Just a moment...` | Cloudflare |
| `Checking your browser before accessing` | Cloudflare / generic |
| `Enable JavaScript and cookies to continue` | Cloudflare |
| `Attention Required! \| Cloudflare` | Cloudflare |
| `cf-error-details` **+** `challenge` | Cloudflare |
| `Access Denied` **+** `Reference #` | Akamai |
| `Reference #18.` / `Reference #9.` | Akamai |
| `Request unsuccessful. Incapsula incident ID` | Imperva |
| `_Incapsula_Resource` | Imperva |
| `captcha-delivery.com` | DataDome |
| `px-captcha` | PerimeterX |
| `Please verify you are a human` | generic |
| `Pardon Our Interruption` | Distil |
| `unusual traffic from your computer network` | Google |
| `The requested URL was rejected` | F5 ASM |
| `Radware Bot Manager Captcha` | Radware |
| `Are you a robot?` | generic |
| `Checking if the site connection is secure` | generic |
| `awswafintegration`, `aws-waf`, `challenge.js` **+** status 202 or 405 | AWS WAF |

### 6.3 Cookies

| Cookie | Meaning | Use |
|---|---|---|
| `cf_clearance` | Cloudflare challenge **passed** | Informational |
| `_abck`, `bm_sz` | Akamai sensor cookies | Informational |
| `visid_incap_*` | Imperva issued a session | Informational |
| `datadome`, `_px3`, `pxcts` | Challenge issued | Informational |

Cookie presence indicates the site uses protection. It is **not** evidence of a block, and must never be the sole signature.

### 6.4 JS-shell detection (200 but not meaningful)

These are not `BLOCKED` — they are "cannot assess content":

| Marker | Result |
|---|---|
| `<noscript>` **+** `enable JavaScript` | `UP_REACHABILITY`, low confidence |
| Body < 2 KB, contains `<script src=`, no target marker | `UP_REACHABILITY`, low confidence |
| Empty SPA root (`<div id="root"></div>`) | `UP_REACHABILITY`, low confidence |

Never report these as `DEGRADED`. We did not fail to observe a problem; we failed to observe anything.

---

## 7. Semantic checks

Configured per target. All optional.

| Check | Passes when |
|---|---|
| `status` | status ∈ set |
| `body_contains` | substring present (case-insensitive) |
| `body_not_contains` | substring absent |
| `body_regex` | regex matches |
| `title_contains` | `<title>` contains |
| `header_present` | header exists |
| `header_name` | header to compare; required when `header_value` is set |
| `header_value` | `header_name` equals this value |
| `json_path` | dot-separated path resolves in the JSON body |
| `json_value` | value at `json_path`, compared as text (`fmt.Sprint`) |
| `min_body_bytes` | body length ≥ n |

Outcomes:

- No semantic check configured → `UP_REACHABILITY`, confidence **low**
- All configured checks pass → `UP`, confidence **high**
- Any check fails → `DEGRADED`, confidence **medium**
- Body was a JS shell (§6.4) → `UP_REACHABILITY`, confidence **low**, semantic skipped

---

## 8. Decision function

```go
func classify(t Target, r Response) (State, Confidence, Reason) {
    // 1. transport
    if r.Err != nil {
        return transportClass(r.Err), ConfidenceFor(r.Err), r.Err.Error()
    }

    // 2. challenge — before status, before semantic
    if sig := challengeSignature(r); sig != "" {
        return Blocked, Medium, sig
    }

    // 3. expected status
    if in(r.Status, t.Expect.Status) {
        if isJSShell(r.Body) {
            return UpReachability, Low, "no assessable content"
        }
        if !t.Expect.HasSemantic() {
            return UpReachability, Low, "reachability only"
        }
        if ok, why := runSemantic(t.Expect, r); !ok {
            return Degraded, Medium, why
        }
        return Up, High, "semantic ok"
    }

    // 4. auth / bot wall without a signature (§5.2)
    if r.Status == 401 || r.Status == 403 {
        return Blocked, High, fmt.Sprintf("blocked: %d", r.Status)
    }

    // 5. config errors, never outages
    if r.Status == 404 || r.Status == 410 || r.Status == 405 ||
       (r.Status >= 400 && r.Status < 500 &&
        r.Status != 408 && r.Status != 429 && r.Status != 451) {
        return ConfigError, High, fmt.Sprintf("%d on probe path", r.Status)
    }

    // 6. rate limit / legal
    if r.Status == 429 || r.Status == 451 || r.Status == 999 {
        return Blocked, High, fmt.Sprintf("blocked: %d", r.Status)
    }

    // 7. origin failure
    if r.Status >= 500 {
        return Down, High, fmt.Sprintf("origin %d", r.Status)
    }

    return Degraded, Low, "unclassified"
}
```

---

## 9. Confidence

| Level | When |
|---|---|
| **high** | Transport resolved and semantic passed; or unambiguous challenge / origin 5xx |
| **medium** | Single-signature challenge; semantic mismatch; a DNS-derived `DOWN` (needs corroboration) |
| **low** | No semantic check (reachability only), JS shell, flapping (>6 transitions/24h), single observation |

Confidence propagates: a `DOWN` derived from a `low`-confidence probe is not promoted to `INCIDENT` on its own - it needs a second observation.

**Implemented:** the classifier assigns `high`, `medium`, or `low` from the decision path (a passed semantic assertion is high, a semantic mismatch or single-signature challenge is medium, reachability-only and JS shells are low). The flapping rule lives in `store.Record`: after the state transition is applied, the store counts `state_change` rows for that target and vantage inside the probe's own 24-hour window, and when there are more than six it rewrites the just-written probe's confidence to `low`. The window is anchored to the probe's timestamp rather than wall-clock now, so a backfill is judged against the day it belongs to. The stored value is what the API and the drawer read, so a reader does not have to replay history to learn that the target was bouncing.

---

## 10. Overrides

Per-target escape hatches, all explicit:

```yaml
classify:
  treat_403_as: blocked        # or down (rare, for APIs)
  treat_404_as: up             # for endpoints where 404 is a valid answer
  ignore_challenge: false      # never set true for service targets
  expected_issuers:            # learned automatically if omitted
    - "DigiCert"
    - "Let's Encrypt"
  max_body_bytes: 32768
```

`ignore_challenge: true` exists only for API targets that return a challenge-looking body legitimately. It must be logged at warn level and shown in the UI as "classifier override active."

---

## 11. Hard-target recipes

Banks, airlines, socials, and marketplaces will block a container forever. Measure them honestly:

| Class | Recipe | Expected |
|---|---|---|
| **Retail bank** | `probe: tls` + `GET /robots.txt` | Usually `BLOCKED` on HTTP → falls back to TLS → `UP` if the edge is serving |
| **Airline** | `GET /robots.txt` on the static/asset host, not `www` | Often `UP`; `www` will be Akamai-blocked |
| **Social** | `GET /robots.txt` | Reliably `200`; the most bot-friendly path on the internet |
| **Hyperscaler** | Status API + a static object from their CDN | `UP` with high confidence |
| **CDN-fronted SaaS** | `GET /.well-known/security.txt` | Small, static, rarely challenged |
| **Government** | `probe: tcp` + `GET /robots.txt` | `UP_REACHABILITY` |
| **Anything >80% blocked** | Downgrade to `probe: tls`, tier 3, then `UNMEASURABLE` | Excluded from health |

If a target is `UNMEASURABLE`, say so in the UI. Do not let 38 bot-walled targets make the board look permanently on fire. Probes continue at the configured interval so the rolling window can see a wall lift; a later change may floor the cadence for corroborating unmeasurable vantages.

---

## 12. Anti-patterns

These are prohibited, with reasons. Each one has caused a real false-alarm epidemic in some monitoring tool.

| Anti-pattern | Why it is wrong |
|---|---|
| Treating `404` as DOWN | The path changed; the service is fine |
| Treating `403` as DOWN | Bot protection is not an outage |
| Treating `429` as DOWN | Rate limiting is not an outage |
| Treating `HEAD` `405` as DOWN | Many servers reject HEAD |
| Treating `NXDOMAIN` as DOWN without DoH check | Hides DNS tampering and misdiagnoses resolver failures |
| Treating a single failure as DOWN | One packet is not an outage |
| Relying on `User-Agent` to avoid blocks | WAFs fingerprint TLS, not headers |
| Evading bot protection | Violates P2; produces invalid data |
| Pinning leaf certificate SPKI | Fires on every legitimate renewal |
| Following redirects without re-checking private IPs | SSRF |
| Counting `BLOCKED` in the health index | Makes the board permanently red |
| Marking JS shells as `DEGRADED` | We observed nothing; that is not a fault |
| **Using ICMP as the sole up/down signal** | Most CDNs and clouds drop it by policy |
| **Treating traceroute `*` hops as loss** | Routers rate-limit TTL-exceeded; stars are not evidence |
| **Scheduling traceroute** | It is a 90-packet walk across third-party routers; on-demand only |
| Using `tcpping` success as proof the app works | A load balancer answering is not a healthy origin |
| Treating a Tor-vantage failure as an outage | Exits are blocklisted by design; a failure there is expected |
| Averaging latency across vantages | Different paths are different measurements |
| Chaining proxies | Multiplies latency and variance, and tells you nothing about any single path |
| Comparing resolvers to each other for a GeoDNS target | Different edges are normal; compare each resolver to its own history |
| Raising `TAMPER` on one resolver signal | Highest-severity claim; needs a second, independent signal |

---

## 13. Golden fixtures

The suite has two halves, and both run offline in CI. The decision table lives in
`internal/classify` as one case per rule, so the expected value sits beside the
input. A recorded file is used where the *wire shape* is the thing under test:
`internal/classify/testdata/fixtures/` holds raw HTTP responses and transport
error classes, and `fixtures_test.go` parses the status line, headers, and body
into the classifier's input before asserting the documented outcome.

```text
internal/classify/testdata/fixtures/
  cf-challenge-403.http
  forbidden-403.http
  js-shell-200.http
  legal-451.http
  origin-404.http
  origin-503.http
  plain-200-reachability.http
  plain-200-semantic-pass.http
  rate-limit-429.http
  semantic-mismatch-200.http
```

The set is deliberately representative rather than a transcript of every rule:
each file pins one branch (challenge, plain block, rate limit, legal block,
origin error, configuration error, reachability-only, semantic pass, semantic
mismatch, JS shell). The other rules are table cases, where a raw file would only
repeat the same struct literal with more punctuation. Captured third-party
payloads are the one other file-based set, under `testdata/feeds/`, because a
feed's shape is not ours to construct.

Each fixture is a small file with a metadata preamble and an optional request
transcript that keeps it readable as a report excerpt:

```http
# expect: blocked
# confidence: high
# reason-contains: challenge
--- request
GET / HTTP/1.1
Host: example.com
--- response
HTTP/1.1 403 Forbidden
cf-mitigated: challenge
content-type: text/html

<html>Checking your browser before accessing.</html>
```

`expect` and `confidence` are required and use the wire names (`up`, `down`,
`blocked`, …; `high`, `medium`, `low`). `reason-contains` and `body-contains` are
optional: the first asserts part of the stored reason, the second supplies the
target's content contract so the semantic branch is exercised. A transport
fixture is the same file with `# error-class: dns_nxdomain` instead of a response
section.

Adding a WAF signature without a test case is not allowed to merge: a table row
when the decision is the thing under test, a fixture when the raw shape is. That
rule is what keeps the classifier honest over time.

---

## 14. Changing this document

Classifier changes are behaviour changes and need:

1. A new or updated case in the decision table (`internal/classify`), or a fixture under `internal/classify/testdata/fixtures/` when the raw wire shape is what changed
2. A note in `CHANGELOG.md` under "Classifier"
3. A re-run of the corpus against 7 days of recorded production probes, with the diff in state counts shown in the PR

Rule 3 matters: a signature tweak that reclassifies 4% of your corpus as `BLOCKED` is a big deal, and should be visible before merge, not discovered a week later.
