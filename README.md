# gosint

Name a GitHub account and read what it has left in public: its repositories, the organizations it quietly works inside, the advisories that credit it, the addresses in its commits, and the people it actually builds with.

**No AI anywhere.** Every record comes from a measured probe against a real endpoint, and every record says whether it was stated by GitHub or inferred by this tool.

Three faces, one engine: a CLI, a terminal UI and a web UI all read the same typed records.

## Install

Download a binary for Linux, macOS or Windows from the [releases page](https://github.com/sondt99/gosint/releases). Each release carries a `checksums.txt` to check the download against, and the binary needs nothing installed beside it.

With a Go toolchain:

```bash
go install github.com/sondt99/gosint/cmd/gosint@latest
```

Or build from source:

```bash
git clone https://github.com/sondt99/gosint && cd gosint
go build -o gosint ./cmd/gosint    # binary in this directory: run it as ./gosint
go install ./cmd/gosint            # or put it on your PATH, in $(go env GOPATH)/bin
```

No Node is needed to build. The web UI's compiled assets are committed and embedded in the binary.

## Use

```bash
gosint scan octocat                       # markdown report to stdout
gosint scan octocat --format json         # full JSON
gosint scan octocat --format csv --section relations
gosint tui octocat                        # interactive terminal UI
gosint serve octocat                      # local web UI on 127.0.0.1:7788
gosint runs                               # previous runs held in the cache
gosint show 3 --format md                 # re-render a stored run
gosint diff octocat                       # what changed since the previous scan
gosint repo acme/engine --author octocat  # every commit one account made in one repository
gosint repo acme/engine                   # who committed to a repository, how much and when
gosint scan octocat --resume              # continue a scan that was cut short
gosint publish octocat                    # push the newest stored scan to a shared database
```

`gosint` reads `GITHUB_TOKEN`, `GH_TOKEN` or `GOSINT_TOKEN`, and falls back to `gh auth token`. It also runs with no token at all, described below.

### Looking into one repository

A scan spreads over an account and takes a little from each repository: the account's own commits, the newest several hundred, in 25 repositories. `gosint repo` reads one repository to the end.

With `--author` it is one account's commits there, every one of them, with the names and addresses it committed under and when each was in use. That is where an address from years ago, before the account switched to a privacy address, is still written. Without `--author` it is the repository's own picture: who committed, how much, over what period, and how much of it is signed. Other people are counted by the account GitHub links their commits to, and their addresses are not listed.

It costs one request for every hundred commits, so the default cap is 10,000 commits with a token and 3,000 without. `--max` moves it. Dates come back in UTC from this endpoint, so unlike a scan it cannot say what time zone a commit was made in.

### Reading what the scan says about itself

A report never leaves an empty section to speak for itself. Everything the scan has to say about its own result is listed, in three kinds that mean different things:

| Kind | Meaning | Example |
|---|---|---|
| **Gap** | The scan fell short there. The section may be missing data, so an empty one is not evidence of anything | "the newest 300 of 1518 commits" |
| **Left out on purpose** | Found, and deliberately kept out of the report | private repositories the scanning token could see |
| **Note** | The result is complete as it stands, and this explains it | "no advisory credits found, and the parser was checked" |

Only gaps are counted in the summary. `gosint scan --format csv --section warnings` writes all three with their kind, and `gosint diff` uses the kind to decide whether a difference between two scans may be claimed as a change.

## What it collects

| Collector | What it gets |
|---|---|
| `profile` | Identity, social links, SSH and GPG keys with their bound addresses, gists |
| `orgs` | Public organizations and their public repositories, plus organizations **inferred** from the commit trail |
| `repos` | Every owned public repository including forks and archived, with full metadata. Repositories the account was only added to are listed apart, as a collaborator, and are not counted as its own |
| `contribs` | Yearly commit, pull request, review and issue volume, including repositories the account does not own |
| `releases` | Tags and releases the account personally cut |
| `commits` | Commit detail across repositories, counted once per hash. The search sample reads three pages of a hundred and then keeps going, to six without a token and ten with one, until the commits it holds reach back half a year: three hundred of an account that commits daily can be three days, and three days say nothing about how it works. Search itself stops at a thousand results |
| `prs` | Pull requests authored anywhere public, with merge state and exact totals |
| `advisories` | Security advisories that credit the account, with the affected repository and the credit role |
| `emails` | Addresses read from commits, GPG keys and the profile, plus leads to possible other accounts |
| `stars` | What the account starred, each with the date it was starred |
| `activity` | Recent public events: a window of days or weeks, never a history |
| `mentions` | Public threads, opened by someone else, that **name the account**: a maintainer's thanks, a credit for a finding, a request for a review. Issues and pull requests come from GitHub's index of mentions. Discussions have no such index and are found by their text, with the passage that matched. Works with no token |
| `discussions` | Public discussions the account opened, and ones somebody else opened that it commented in. Works with no token |
| `issues` | Issues the account opened, and ones somebody else opened that it commented in. Works with no token |
| `removed` | Commits a later push took out of a branch: a force push, an amend, a reset. GitHub keeps serving them by their id. A push that replaces a branch with an unrelated history removed everything the branch held, and that is read from the old tip |
| `declared` | What the account says about itself beyond the user record: pronouns, status, programme flags, pinned items, who it sponsors, where its funding files send money, and every account its profile README links to. The sponsorships need no token |
| `elsewhere` | Accounts on other services tied to this one: Keybase proofs, crates.io, GitLab, Docker Hub, Hacker News, Gravatar by an address the account commits under. Every row says what its tie rests on, down to a shared name, which is a lead and marked as one. Works with no token |
| `packages` | What is published to npm, PyPI and crates.io from the account's repositories, and the registry account that publishes it. Works with no token |
| `web` | Archived copies of the profile page, one a year, with the display name each one showed, and stories on the open web that link to the account. Works with no token |
| `unlinked` | Commit authors in the account's own repositories whose address belongs to no GitHub account. In a person's own repository those are often the person, on another machine. Matched to the account by a name it commits under or an address already tied to it, they are leads to another of its addresses; unmatched, no address is recorded at all. Works with no token |
| `access` | Where GitHub says the account has been **let in**. Every issue, pull request and comment carries its author's standing in that repository, and a concealed organization member reads `MEMBER` to a fellow member and `COLLABORATOR` to everybody else. Recorded as an outside observer is shown it, so the report never states a membership GitHub hides. Access to an organization's repositories with no public membership is the finding |
| `footprint` | Where the account's repositories are served from, in GitHub's own records: the Pages record with its custom domain, and deployment records with the host and the app that deploys them. Deployments work with no token |
| `circle` | What the accounts around this one say about themselves, counted up: where the ones it follows say they are and who they say they work for, and the same for its followers. **No account is ever named.** A lead about the account's own place and employer, and nothing more |
| `code` | Files in other people's repositories that name the account: a `CODEOWNERS` file making it a required reviewer, one of its commit addresses in a manifest or authors file, its login in a maintainers file. Needs a token |
| `relations` | Ranked interaction strength with every other account the scan touched |

Two more sections ride along on collectors that were already running, so they cost nothing:

| Section | What it holds |
|---|---|
| Signing keys | Which keys the account's commits are signed with, read out of the signatures themselves, and whether its profile still lists each one. A key it signs with and no longer shows is the finding. GitHub signs what is committed in a browser with its own key, so the share of work done in the browser is readable too. Only a full commit walk returns signatures, so a scan with no token has none |
| Contribution calendar | Every day of every year, with what the days add up to: the longest run of consecutive days, the longest quiet spell, the busiest day, the share falling on a weekend by the UTC date GitHub stamps. The counts are GitHub's own and include private contributions where the account shows them, so a day's count is activity and not public commits |

Five of those reach outside GitHub: `elsewhere`, `packages` and `web` ask package registries, Keybase, the Wayback Machine and Hacker News. That tells each service which account is being looked up, so `--no-external` turns every such request off and the collectors record what they then left undone.

The web report also draws five charts from that data: what hours of the week the commits found by search fall in, which weekdays the account is active on across every day the calendar holds, public and private activity by year, the languages it writes in, and stars given month by month. The first two answer different questions on purpose. The hours chart has the hour in it, and the stretch of hours that holds half the commits, but only as far back as the sample reaches; the weekday chart has every day GitHub records, years of them, and no hour at all. Each says what window it covers, and the hours chart says nothing about the week under a fortnight of it.

### The time zone is in the commits

A commit records the UTC offset of the machine that made it, and the commit search returns that offset untouched. The ordinary commits endpoint rewrites every time to UTC, which is why this is easy to miss. So a report states which offsets the account's commits carry (for example `UTC+07:00` on 299 of 300), and the weekday and hour chart places each commit at the hour on its author's own clock. It is where the clock was set, stated by the data; what that says about where the person was is the reader's call.

## Public data only, whoever runs the scan

A report describes public exposure, so it must read the same no matter whose token ran it. That turned out to need enforcing, because several GitHub surfaces answer relative to the **caller** rather than the target. Each of these was found by measuring, with a token holding the `repo` scope:

| Surface | What the token saw | Actually public |
|---|---:|---:|
| An organization's repository list (`type=all`) | 27 repositories | 0 |
| Pull request search for one author | 608 | 99 |
| Commit search for one author | 6692 | 1515 |

Left alone, the private part lands in the report looking exactly like a public finding. So the queries ask for public data explicitly (`type=public`, `is:public`), collectors drop anything flagged private, and one gate in the engine refuses any private repository no matter which collector hands it over. When that gate drops something the report says how many, never which.

The practical advice: scan with a token that has **no scopes ticked**. It gets the full 5000 requests an hour and cannot see anything private in the first place.

## Running without a token

A token is not required. Measured against the live API:

| | With a token | No token |
|---|---:|---:|
| core REST | 5000 per hour | 60 per hour |
| search | 30 per minute | 10 per minute, in a bucket of its own |
| GraphQL | 5000 points per hour | **0, not available at all** |

The search bucket is what makes a tokenless scan worth running. Core is scarce, so everything that costs one core request per item is cut right down, and commit and pull request history move to search, which core spending does not touch. A few search pages return commits across every public repository, including ones the account does not own, with the author address on each.

Measured on one small account, no token and no cache, against a full scan with a token:

| | With a token | No token |
|---|---:|---:|
| repositories | 104 | 104 |
| commits read | 275 | 300 |
| pull requests | 77 | 77 |
| email addresses | 2 | 2, the same two |
| ranked relationships | 76 | 60 |
| yearly contribution rows | 6 | 0 |

That run cost 16 core requests and took 57 seconds. The one thing a tokenless scan cannot get is the yearly contribution totals, which exist only in GraphQL, and who starred the account's repositories, which GitHub answers with 401 for an anonymous caller. Both gaps are written into the report rather than left as empty sections.

```bash
gosint scan octocat --anonymous      # force this mode even when a token is available
```

When the allowance runs out mid scan the collectors stop asking, record what they could not read, and the scan still returns. It does not sit waiting an hour for the window to roll over.

## Relationship ranking

`relations` answers "who does this account actually work with" with numbers. Each signal keeps its raw count, so the score can be recomputed or disputed:

| Signal | Weight | Why that weight |
|---|---:|---|
| co-author on a commit | 12 | Near proof of direct collaboration |
| following each other | 10 | Both sides opted in |
| pull request into their repository | 6 | Deliberate contribution into someone's own work |
| reviewed their pull request | 6 | Read and judged their code |
| shared repository | 5 | Both committed to the same codebase |
| shared organization | 4 | Institutional link |
| one way follow | 3 | Interest, not interaction |
| commented on a thread they opened | 2 | Took part in a conversation they started |
| a star, in either direction | 1 | Cheapest possible action, only meaningful in volume |

A co-author named by a real address rather than a GitHub privacy address is resolved by asking which account GitHub attributes commits from that address to. GitHub only attributes a commit to an account that has verified the address, so that is evidence of ownership.

Strength is read straight off the score and is **absolute**: 40 or more is strong, 20 moderate, 10 weak. It is deliberately not relative to the strongest relation in the report. The first version was, and one outlier wrecked it: an account with dozens of pull requests into a single repository pushed two accounts that follow each other and share a repository down to the lowest band.

A relation built only from stars or a one way follow is marked inferred. Shared code, or following each other, is marked as stated.

## Traps this tool is built around

Each was measured against the live API, not read in documentation.

1. **Fork pollution.** `search/commits?q=author:<login>` returned **410,364** results for an account with a few thousand real commits, because every fork re-counts the same commit. Everything is counted once per commit hash.
2. **The 1000 result ceiling.** Every search query dies at page 1001 with HTTP 422. Full pull request history is recovered by cutting the date range in half until each window holds fewer. A range can be given to the second, which was not obvious and not assumed at first: a day holding 72,490 results split into 36,965 and 35,525 by putting a time of day on each end. So a single very full day is not a wall. On a real day of 8,988 pull requests all 8,988 were read. What remains out of reach is more than 1000 results inside one second, or a history so large that planning it would exceed its budget of 240 counts, and the report says which.
3. **The events window.** `users/{u}/events/public` caps at 300 records, roughly five days for an active account. It is a live feed, not an archive.
4. **Attribution by patch.** Reading a commit's `.patch` looks like a free way to get an author address. For a merge commit it returns the patch series, and the address in it belongs to whoever wrote the merged commits. Addresses here come only from commits GitHub itself attributes to the account.
5. **People are not organizations.** Not every repository owner an account commits into is an organization. An owner GitHub types as a user is a person, and is never listed as a hidden membership.
6. **Not every 403 is a rate limit.** GitHub answers 403 to say "slow down" and also to say "no": a contributor list too large to serve, an organization behind single sign on. Read as a rate limit, one such refusal closed the whole allowance and failed every later request unsent. A refusal is now just a refusal.
7. **The repository list is not a list of owned repositories.** Asked for everything, GitHub also returns repositories the account was only added to. For one well known account that was 189 of 197. They are marked as such, and lend the target neither their stars nor their language.
8. **A profile address proves nothing.** The address on a profile is whatever its owner typed. Searching profiles for one well known address returned seven different accounts publishing it. An account that publishes the same address as the target is reported as a lead, never as the same person.

See [docs/FEASIBILITY.md](docs/FEASIBILITY.md) for the measured capability matrix, including what is permanently blocked.

## The web UI

`gosint serve` runs it locally, on loopback only. The local page lists the scans kept on the machine, opens any of them, and for an account scanned before shows what changed since the previous scan, in the same words `gosint diff` prints.

Loopback only means more than the listening address. A page open in your browser is also a loopback client, so the server checks that the request names a loopback host (which stops a hostile page pointing a domain of its own at `127.0.0.1` and reading the answers) and refuses API requests a browser says came from another site.

It is also deployable to Vercel:

```bash
npx vercel deploy --prod
```

The repository ships `vercel.json` and one small Go function per route under `api/`.

**A hosted deployment is not equivalent to the CLI, by design.** A serverless function has a wall clock limit (300 seconds on Vercel's Hobby plan), a read only filesystem, no cache between invocations, and it cannot stream. So the hosted path runs a bounded scan: commit and pull request history come from the search sample rather than a full walk, and the report says so in its own warnings.

A hosted scan runs **one collector per request**. The page holds the report so far and posts it back with each step, which is what lets it show a real log line as each collector returns, and gives every collector the platform's full time limit to itself. The server keeps no state, so the report it is handed is untrusted input: before a collector can build a request from it, every repository name and login in it is checked against the shape GitHub allows and anything else is dropped.

**One repository's commit history is on the page too**, under the username field: a repository as `owner/name`, and optionally one account. It is the same read `gosint repo` does, through `/api/repo`, with the same rule about other people's addresses: named an account, the answer carries that account's own addresses and commits; named none, it counts authors by the account GitHub links their commits to and carries nobody's address. The repository must be public, which the server establishes against GitHub's own record rather than trusting what it can see with its own token.

A hosted read is capped at 2,000 commits, which is what fits in one invocation with room to spare, and a history that stops there says so in its own warnings rather than coming back silently short. The command line reads 10,000 by default and has no wall clock. Locally, `gosint serve` reads the whole history and keeps it the way `gosint repo` does, so `gosint runs` lists it afterwards.

`gosint serve --hosted` runs that same stateless interface on your own machine, for testing it without deploying.

**Sharing a deployment.** A visitor who pastes their own token spends their own GitHub allowance. A visitor who does not spends something shared: GitHub's allowance for callers with no token, 60 requests an hour for everyone leaving through the same address, or the owner's own allowance if the deployment was given a token. So those scans are limited per visitor address, to about six an hour by default. A visitor past the limit is told so and told that their own token lifts it.

| Setting | Effect |
|---|---|
| `GOSINT_VISITOR_RUNS` | Collector runs one visitor may spend an hour on the shared allowance. A scan is one run per collector, and one repository history is five, because reading two thousand commits is twenty one requests where a collector spends a handful. `0` turns the limit off |
| a key value store attached to the project (`KV_REST_API_URL` and `KV_REST_API_TOKEN`, or the `UPSTASH_REDIS_REST_*` pair) | The count is shared by every instance, and the limit is exact |

**A deployment with no token of its own is small, and the page now says so before it costs anything.** Measured on the live deployment: one full scan spends about 28 to 30 core requests of the anonymous allowance of 60 an hour, and the profile collector alone spends 5. That is about two scans an hour for everybody using the site together. The cover prints what is left, in whole scans, and when that reaches zero the Start button no longer starts one: a scan begun there reads the profile, is refused every part after it, and is kept as one of the three readings of that account this deployment holds in a day, as the newest, which is what the account's page then shows. A token of the visitor's own is not limited this way and is offered in the same breath. Setting `GITHUB_TOKEN` on the deployment raises the shared allowance from 60 an hour to 5,000, with the consequence named below.

Without a store the count is kept in the running instance. That stops one visitor scanning again and again, which is the ordinary case, but it does not hold across instances or a cold start. The store path is written to the documented REST interface and tested against a stand in for it, not against a live store. For a deployment meant for one person or one team, the platform's Deployment Protection in front of it is simpler than either.

Token handling on a hosted deployment: the visitor may paste their own token, which travels with each request in `X-GitHub-Token`, is never stored on the server and never logged. In the browser it is kept for the tab's lifetime unless the visitor ticks "Keep it on this device". With no token the scan still runs, on the anonymous plan above. Set `GITHUB_TOKEN` on the deployment only if you intend everyone who can reach the URL to spend your allowance.

The page renders text that scanned accounts control, so it treats a profile as adversarial input: links are rendered only for plain `http` and `https` addresses, a content security policy stops any injected script from running, and the Markdown and CSV exports neutralise formula and markup injection.

The one exception is the avatar, which is the only thing on a page the reader's own browser fetches from somewhere other than this server. It costs something real and is worth knowing: GitHub learns the address of whoever opens a page and which account's page it was, and the image is the one on the account now rather than the one at the time of the scan, so it is the only part of a stored page that is not a photograph. The address is held to `avatars.githubusercontent.com` in the code as well as in the policy, because a page that writes an address from a report into an `<img>` and relies on a header to save it is one header away from telling an attacker who is reading what.

### Keeping scans, and serving one at `/{login}`

A deployment keeps nothing by default. A hosted scan lives in the visitor's browser and is gone when the tab closes, which is the right default and also means there is nothing to serve at a stable address.

Given a Postgres database it can keep finished scans and serve one at `/{login}`, with no scan running and no GitHub quota spent. The page says the scan's own date in its header: a stored report is a photograph, and a reader who takes it for the present is being misled by it. Every warning the scan recorded is carried through, and an account nothing is stored for gets a page that says so, with the scan form offered, rather than an empty report that would read as an account with nothing to find.

**Storing is a decision about publishing.** Every fact in a report is already public on GitHub. What is new is the aggregation: one URL that a search engine will index, holding an account's addresses, the time zone its commits imply, who it works with, what it removed from its branches and the names it used in earlier years.

So the default stores nothing at all, and an operator opens it up deliberately, knowing which of three things they are choosing:

| | stored | listed and indexed |
|---|---|---|
| nothing set | no | no |
| `GOSINT_PUBLISH=<logins>` | the named accounts | the named accounts |
| `GOSINT_PUBLISH_ALL=quiet` | every scan | none |
| `GOSINT_PUBLISH_ALL=1` | every scan | every scan |

The last row is a public directory: anybody who can reach the page can scan anybody and the result becomes a page about that person, on the cover's list and open to search engines. That is a real decision about other people and not a storage setting, which is why it is written out here rather than left to be discovered.

| Variable | Effect |
|---|---|
| `GOSINT_DATABASE_URL` | The Postgres database, as `postgres://...`. Unset means storing is off, which is the default and changes nothing about how a scan behaves |
| `GOSINT_PUBLISH` | Comma separated logins that may be stored and published. Empty or unset stores **nothing at all** |
| `GOSINT_PUBLISH_ALL` | `1` stores **and publishes** every finished scan instead of only the named ones: the cover lists each one and its page asks to be indexed, so a visitor who scans somebody has made a page about them that anybody can find. `quiet` stores every scan and publishes none, which is a page at its own address carrying `noindex` and on no list |
| `GOSINT_HOSTED_WRITE` | `1` lets a scan the **browser** carried between steps be stored. Off unless set, and no longer needed for the ordinary case: see "where a running scan keeps its report" below |
| `GOSINT_ADMIN_TOKEN` | The bearer token `DELETE /api/stored?login=<login>` asks for, which removes an account and its scan. With no token configured that route refuses everything |
| `GOSINT_CLAIM` | `1` lets an account publish its own page by proving it holds the login, as below. Off unless set, so a deployment that wants only the hand written list keeps exactly today's behaviour |
| `GOSINT_CONTACT` | Who to write to about a page on this deployment. Claiming needs it and is off without it: a page published at an account's request is largely about other people, and they are owed an address |
| `GOSINT_STORE_MAX_MB` | The most megabytes of stored reports the store may hold. Unset is 384, which fits about a thousand accounts and is a safe share of the gigabyte a small managed plan gives. `0` turns the ceiling off, for a database whose size is looked after elsewhere |

The connection string is a credential and belongs only in the environment: on the deployment, and in a git ignored `.env` locally. It is never written to a file in this repository, never logged, and never put in an error a visitor can see. Anything that shows a database failure strips it first, because the transport writes the address it was asking into its own error text.

A scan that could not be stored is still a scan. It comes back to the visitor with a note saying the copy was not kept, and nothing about the report itself changes. A deployment with no database behaves exactly as one that was never given storage.

Reading what is kept: `/{login}` is the account's scan, and `GET /api/stored` lists the ten most recently scanned published accounts. That is a cap and not a page: there is no offset, no cursor and no total, so the route cannot be walked and does not answer how many accounts a deployment holds. Each of those pages stays reachable at its own address; what is withheld is the roll of everybody ever scanned here, which is worth more to somebody collecting people than the sum of its entries. **An account keeps a history here.** `/{login}` is its newest reading and `/{login}/{id}` is any of the earlier ones, with `GET /api/stored?login=<login>&scans=1` listing them. A deployment keeps the newest thirty readings of an account and takes at most three a day of it, counted on the account and not on the visitor: without that cap one account scanned in a loop would fill the store by itself and every other account's history would be what paid for it. The window rolls rather than resetting at midnight, which is what lets a reader be told the minute the next reading is possible. The local store is the other thing: `gosint runs` lists every scan your own machine has kept and `gosint diff` compares two of them, and none of that is touched by what a deployment keeps.

**A link to a stored scan unfurls into a card.** `/{login}` carries Open Graph and Twitter tags, and `GET /api/og?login=<login>` draws the picture they point at: the account's own face and its own name, and nothing else. An account this deployment holds nothing for gets no tags and no card, because a link that unfurls into an empty frame is worse than one that stays a link.

**The card carries no finding about the person**, and that is a decision about people rather than about design. A platform unfurls a card into a chat by itself, so whatever is on it is shown to everyone in the room whether or not any of them follows the link. A count of repositories or of commits is a finding; putting one on a card publishes it to readers who never asked for it and never opened the page. The findings are on the page, behind a deliberate click. Not even the date the scan was read is drawn: the description beside the card says what the account **had** left in public, which tells a reader the card is a photograph without putting a date on anybody. The date is still sent as `og:updated_time`, which no reader sees and which the platforms use to decide whether a page is worth reading again.

**The card's address carries the id of the scan it was drawn from**, and that is the whole answer to the one thing that would otherwise make these cards wrong over time. Every platform that unfurls a link caches the picture by its address, several for a long while and one or two for good, so an address that never changed would go on showing a scan from weeks ago. With the id in it, the same scan is the same address and stays cached, and a new scan is an address no cache has seen. What it cannot fix, and nothing on a server can: a link already posted in a chat is usually rendered into that message once and frozen there, and only the page behind it is current.

Both of those need the server, and that is why `/{login}` is a function and not the static rewrite it used to be: the crawlers that read meta tags do not run JavaScript, and they fetch one image by address and refuse SVG. The card is drawn in Go, set in the page's own typeface. The woff files the page already serves were unwrapped to the SFNT inside them and embedded, so the card and the page it links to are set alike and nothing was downloaded to make that true.

**Every time this page shows is UTC, and says so.** Not the reader's own clock, which is friendlier for a calendar and wrong here: every timestamp inside a report is UTC, because GitHub stamps them that way and the collectors keep them that way, right down to the contribution calendar counting days by the UTC date. A page that rendered the scan's own date locally would put two zones in one document and mark neither, so a reader in Hanoi would read a seven hour gap between "scanned 23:35" and a commit at 16:35 that is not there.

`gosint publish <user>` pushes the newest scan held on your machine to that database and marks its page as published; `gosint publish --remove <user>` deletes the account and every scan of it. It reads `GOSINT_DATABASE_URL` from the environment and says so plainly when none is set.

#### Where a running scan keeps its report

A hosted scan is one request per collector, because a serverless function cannot stream and is killed at a wall clock. Where the half finished report waits between those requests decides whether the finished one can be kept at all.

It used to wait in the browser: each step answered with the report so far and the page posted it back with the next one. Everything about that works except the one thing storing needs. The step handler cleans what comes back of every record a collector could turn into a request, but cleaning is not checking, and nothing on the server can tell a report its own collectors produced from one a visitor wrote. So `/{login}` could only hold scans pushed in with `gosint publish`, and `GOSINT_HOSTED_WRITE=1` existed for an owner willing to trade that away.

Given a database, the report waits there instead, under a run id the server mints:

```
POST /api/step?target=T&collector=profile&run=new   starts one, answers with its id
POST /api/step?target=T&collector=C&run=<id>        runs C, writes the report back
POST /api/step?target=T&run=<id>&finish=1           stores what the run reached
```

The page posts no report on any of them, so the finished report never leaves the process that built it and is stored on nobody's word. `GOSINT_PUBLISH` and `GOSINT_PUBLISH_ALL` still decide **which** accounts are kept and which are published; what changed is only that a scan run from the page is now a scan this deployment produced.

Ending is a request of its own and not something the last step does, because a scan does not always reach its last collector: a step can fail, and the limit for visitors can stop a scan part way. Those are kept too, with the server's own gaps where the missing parts are, and the report that comes back from `finish` is the one that was stored, so the page draws what is at that address rather than a second version of it.

**A step this server refuses is written down on the run**, and `finish` turns it into the one sentence that says why the rest of the scan is missing. Without it the reason could not survive: a refusal is answered to the page, the page's own copy of the report goes when the page does, and what was kept carried gaps that said a part was missing and nothing about what stopped it. A reading of an account that got through one collector of twenty seven then read exactly like an account with nothing to find. The column holds this server's own words, never the caller's; an advance clears it, so what it holds always belongs to the step the run is sitting at; and a run nobody refused says nothing, because a page that simply went away is not something this server can explain.

A run lives thirty minutes between steps, an hour in all, and at most two hundred may be unfinished at once across the deployment, which bounds what unfinished scans can cost the store. Nothing here is required: a deployment with no database, one at that bound, or one that would not keep a scan of this account answers the first step with no run id, and the page carries the report exactly as it did before.

Removal, in words, for the page itself: an account that wants its page taken down asks the operator of that deployment, who runs `gosint publish --remove <user>` or sends the `DELETE` above. Both really delete the rows rather than hiding them. With claiming turned on, below, it can also take the page down itself.

#### An account claiming its own page

`GOSINT_PUBLISH` is the operator naming accounts by hand, which is safe and does not scale past the people they know. With `GOSINT_CLAIM=1` and a `GOSINT_CONTACT` address, an account can ask for its own page instead, by proving it holds the login. There is no sign in here and there is not going to be one: the proof is the authorisation, and it is the kind this tool already reads off other services.

1. `POST /api/claim?login=<login>` answers with a one time string, good for thirty minutes. It asks GitHub nothing, so a name nobody holds costs the shared allowance nothing. Asking again while a string is standing keeps that one and does not hand it out a second time.
2. The account publishes the string on GitHub: as the description of a **public gist**, or as the name of a file in one. Measured on 2026-12-12, anonymously: `GET /users/{login}/gists?per_page=100` answers 200 with no token and carries each gist's description, file names, owner and whether it is public, and **not** what is in a file. File contents would be one more request for each gist, so they are not read. Only the newest 100 gists are read, so the string goes in a new gist. A secret gist proves nothing: nobody but a token that can see it could read it.
3. `POST /api/claim?login=<login>&verify=1&proof=<string>` reads it back. The scan behind the page is then run here, by this deployment's own collectors, and published at `/{login}`. A report handed back by a browser is never stored, here or anywhere else: that rule does not change.
4. `DELETE /api/claim?login=<login>&proof=<string>`, with the string still published, removes the account and every scan of it, exactly as the operator's own route does.

**A proof is re-read from GitHub in the request that relies on it, every time.** An account can change hands, and a row saying somebody once proved control is not a proof that they still have it. The string itself stands for thirty days from the last time it was proved, after which a new one is asked for and published; taking the gist down ends it at once. The caller has to name the string as well, so that a page cannot be published or taken down by somebody who never looked at the account.

Every page published this way carries a line in the report itself saying who to write to about it, because a page about an account is largely about the people it works with and none of them proved anything or was asked. `GOSINT_ADMIN_TOKEN` still removes any page, proof or no proof.

What it spends: reading a proof is one GitHub request out of the 60 an hour everybody using the deployment shares, and the visitor is charged for it before the request is made, so a string that is not there costs exactly what one that is there costs. The scan that follows is charged as a whole scan. Every request this route makes is made on the deployment's own credential, so a visitor's own token is not a way past that limit here.

#### How much it may hold

Measured: the largest finished scan of an active account is 1.9 MB of JSON and **362 KB stored**, after gzip. A thousand accounts with their newest scan are 0.35 GB; ten scans each would be 3.5 GB. So the store knows its own ceiling rather than finding out from the database in the middle of somebody's scan.

- **Before a write it asks what it holds**, in one query that reads no report, and decides from that.
- **Over the ceiling, an account already kept is still refreshed.** Its new scan replaces its oldest, so the total barely moves.
- **A new account is refused**, with a message saying the store is full, that nothing was removed, and how to make room. Nothing is ever removed to fit a stranger's scan: an address somebody may be linking to is not something to drop as a side effect.
- **An account keeps its newest thirty readings**, `KeepPerAccount` in `internal/pgstore/ceiling.go`, against `ScansPerDay` in `daily.go`, which takes three a day of one account. The two are a pair: move one without the other and the store either fills far faster than its history is deep, or keeps room for readings nobody may take. The cap is exact rather than nearly right, because the write takes an advisory lock on the account first and both of its writes carry the same condition, so two scans finishing together cannot each count the other's row as absent and a refusal leaves nothing behind. The trim runs in the same transaction as the write, because a serverless deployment has no scheduler and so tidies as it writes.
- **The store records when an account was last read**, at most once a day for each, never for a reader whose own copy was still current, and never in a way that changes what anybody else's cache holds.

`gosint publish --prune` says how full the store is and lists what would go first: an account nobody published before one somebody did, and within each the one that has gone longest without a reader. It removes nothing. `gosint publish --prune --yes` removes the fewest of those accounts that bring the store back under its ceiling, in that order, and stops the moment there is room. Nothing anywhere removes an account on its own.

#### Serving a kept scan from the edge

A read of the store spends no GitHub allowance, so it is the only part of this that scales, and it is made to. Measured on the live deployment before this: the newest-scan answer, the one every reader of `/{login}` hits, was `no-store`, so a thousand readers were a thousand database reads of a 1.8 MB row for an answer that changes a few times a day.

| Answer | `Cache-Control` | `ETag` |
|---|---|---|
| The newest scan of a **published** account | `public, max-age=60, stale-while-revalidate=600` | yes |
| One scan by its id, published | `public, max-age=600` | yes |
| The published listing, and the kept scans of a published account | `public, max-age=60, stale-while-revalidate=600` | no |
| **Anything about an account nobody published** | `no-store` | no |
| Every refusal, every 404, and the removal route | `no-store` | no |

The tag is built from the scan's id, whether the account is published, and the revision of its row, so it changes when a new scan is published, when a page is published or taken back, and when a display name changes. A reader who sends it back gets `304 Not Modified` **without the report being read from the database at all**: the question costs three small columns. An account nobody published is `no-store` on every route and gets no tag, because the difference between a public document and one that is not has to be in the headers and not only in the `noindex` meta, which every answer still carries.

Nothing here sends `Vary`. Vercel's edge already keys on `Accept` and `Accept-Encoding`, and varying on anything a visitor controls would give nearly every request its own entry and undo the whole thing.

**A removed page can still be served from a cache for up to eleven minutes.** A removal cannot reach back into caches that already hold the page, and there is no purge to call from a function, so the bound is the life above: a minute fresh plus the ten the edge may serve stale while it fetches the 404 that replaces it, and ten minutes for one scan held by its id. That is why those numbers are minutes and not hours. The rows themselves are gone the moment the removal returns.

### Working on the UI

The UI is TypeScript and Tailwind, built with Vite.

```bash
cd web/ui
npm install
npm run dev        # proxies /api to a running `gosint serve`
npm run build      # type checks, then writes web/assets
```

Commit the rebuilt `web/assets` along with the source change.

## Rate limits

Measured, not assumed:

| Bucket | Limit | Window |
|---|---:|---|
| core | 5000 | per hour |
| graphql | 5000 points | per hour |
| search | 30 | per **minute** |
| code search | 10 | per **minute** |

Responses are cached in SQLite with ETag revalidation. A 304 costs no allowance at all: running the same scan twice measured 32 core requests cold and 0 warm, with identical output.

## Scope of use

This aggregates public data into a profile of a real person, and the aggregation is what makes it sensitive, not any single field. Keep it to authorized use: reviewing your own exposure, consented assessments, or a scoped engagement.

## License

MIT. See [LICENSE](LICENSE).
