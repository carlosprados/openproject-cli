---
name: opcli
description: Read and change work in an OpenProject instance from the shell with the `opcli` CLI — list and search work packages, view them with comments and history, create, update (custom fields by name), change status along the workflow, comment (with images and @mentions that notify), dry-run any write with server-side validation, relate, watch, attach files, build parent/child hierarchies (epics), export them as Markdown files with frontmatter, bulk-update several work packages, set personal reminders, log and review time (or run a timer), record work done after the fact (backfill), schedule meetings with agenda, participants and outcomes (minutes), view and arrange kanban boards (columns, moving and ordering cards), sync a YAML manifest of projects, versions and work packages into OpenProject repeatably (apply: "[KEY] subject" keys, no setup; adopts replicas), read and edit project wiki pages as Markdown (tree, create, update, rename, move, delete), and manage projects, versions, memberships and notifications; any other API v3 endpoint through `opcli api`. Load whenever the task mentions OpenProject, work packages (WP, #1234), tasks, bugs, epics, milestones, timesheets, time entries, "imputar horas", "apuntar horas", reminders, OpenProject meetings, agendas or minutes ("acta", "orden del día"), OpenProject boards or kanban ("tablero", columns, cards), an OpenProject wiki or wiki page, or turning notes into OpenProject work. Use INSTEAD of calling the OpenProject API by hand.
---

# opcli — OpenProject from the shell

`opcli` talks to an **OpenProject** instance (API v3) with the user's own API
key.

```sh
opcli --help · opcli <group> <cmd> --help      # every command has examples
opcli skill show                               # this document
opcli help filters · opcli help output · opcli help auth
```

Configuration lives in `~/.openproject.yaml` (or `OPENPROJECT_URL`,
`OPENPROJECT_API_KEY`, `OPENPROJECT_PROJECT`, `OPENPROJECT_DEFAULT_TYPE`,
`OPENPROJECT_LANGUAGE`): `url` and `api_key` are required; `project` is the
default for commands that need one; `default_type` is the type of new work
packages; `language: es` writes generated comments in Spanish. Never edit the
file or ask for the key yourself: if it is missing or wrong, tell the user to
run `opcli config init --url <url> --api-key <key>` (it also takes
`--project`, `--default-type`, `--language`, `--file`, `--no-verify`).
The `wiki` commands also need `OPENPROJECT_USERNAME` and
`OPENPROJECT_PASSWORD` (see Wiki).

```sh
opcli whoami -o json          # is the server reachable and the key valid?
opcli config show -o json     # effective configuration (key masked)
```

## Output

Pass **`-o json`** whenever you will read the output. Text output is for humans
and may change. Every command honours `-o json`, writes included. Timestamps
are UTC in JSON; text output shows them in local time, to the minute.

| Command | JSON |
|---|---|
| any `list` | `{total, count, items: [...]}` — `total > count` means more pages |
| `wp get`, `project get`, `user get` | one flat record |
| `meeting get` | the meeting + `agendaItems[]`, each with its `outcomes[]` |
| `wp allowed` | `{<field>: [{id, name}, …]}`, e.g. `jq -r '.status[].name'` |
| `wp fields` | list of `{key, name, type, required, custom, values?, valuesFrom?, help?}` |
| `wp create`, `wp update`, `wp comment`, `wp comment-edit` | the record written (+ `uploaded[]`, `mentioned[]`, `unresolvedMentions[]`) |
| `wp update` with several ids | `{total, count, items}`: the updated work packages |
| any write with `--dry-run` | `{dryRun: true, requests: [{method, path, query?, body?, file?}], mentioned?, unresolvedMentions?}` |
| `time log`, `time update`, `time start`, `time stop`, `wp relation add`, `membership add`, `meeting create`, `meeting agenda add`, `meeting outcome add` | the record created/updated, with its `id` |
| `wp move` | `{total, count, items: [{id, subject, from, to, moved: [{id, subject, from}], kept: [{id, subject, project}], warnings: [], unchanged?, dryRun?}]}`; with `--dry-run` this plan, not `requests` (see Moving) |
| `wp remind` | the reminder (`id`, `remindAt` in UTC, `note`, `remindable`), `replaced: true` if it moved an existing one |
| `time status` | `{running: false}` or the running entry + `running: true`, `elapsed` |
| `wp delete`, `time delete`, `notification read`, … | `{ok: true, message}` |
| `wp flow` | `{project, from, to, startStatuses, throughput, weekly, cycleTime, leadTime, statuses, workPackages}` (see Flow) |
| `wp changes` | `{project, since, until, workPackages, count, events: [{at, wp, displayId?, subject, project, user, kind, field?, from?, to?, text?, diff?, comment?, internal?, activity}]}` (see Changes) |
| `wp backfill` | plan or result: `workPackage`, `startDate`, `dueDate`, `totalHours`, `days[]` (`date`, `hours`, `timeEntryId`), `comment` |
| `wp export --dir` | `{dir, count, created, updated, unchanged, renamed: [{id, from, to}], gone: [ids], downloaded, files: [{id, file, status}]}`; without `--dir`: `{id, markdown}` (see Export) |
| `project snapshot` | `{root, projects: [{id, identifier, name, path, parent?, parentId?, status?, statusExplanation?, description?, active, public, createdAt, updatedAt, url, versions: [{id, name, status, startDate?, endDate?, sharing, description?, createdAt, updatedAt}]}]}` (see Projects) |
| `board list` | `{total, count, items: [{id, name, project, kind, attribute?, columns, createdAt, updatedAt, url}]}` |
| `board get` | `{id, name, project, kind, attribute?, filters, url, columns: [{position, name, value?, queryId, widgetId, total, cards: [{id, displayId?, subject, type, status, assignee?, priority?, dueDate?, project?, position?}]}]}` (see Boards) |
| `board create`, `board update`, `board column …` | the board as `board get`, without `total` and `cards` |
| `board card move`, `board card add` | `{wp, board, from?, to, changed?, value?, position?}` |
| `wiki list` | `{total, count, items: [{slug, title, parent?, children?, depth, project, url}]}`, parents before their subpages |
| `wiki get` | `{slug, title, parent?, children?, depth, project, url, id, version, text}` |
| `wiki create` | `{slug, title, parent?, project, url, uploaded?}` |
| `wiki update` | `{slug, title, parent?, project, url, changed: [text, parent, title], uploaded?}` |
| `apply` | `{dryRun?, problems: [{entry, kind, message}], warnings, projects, versions, workPackages, relations, comments: [{key, action, id?, subject?, changes?: {field: {from, to}}, ignored?, note?}], summary: {action: n}}`; a comment to add is `{key, action: "comment", id?, note: ref}` (see Apply) |
| `manifest from-jira` | the manifest `{adopt_from?, work_packages: [{key, project, type?, subject, parent?, status?, priority?, assignee?, due?, fields?, description?, comments?: [{ref, aliases?, body?}], owns}]}` (YAML in text output); with `--out`, `{ok, message}` (see From Jira) |

Records are flattened from HAL: a link becomes its title plus an id
(`"status": "In progress", "statusId": 7`); Markdown fields are plain strings;
durations stay ISO 8601 (`"estimatedTime": "PT2H"`); work packages carry
`url`, the browser link, and their custom fields by name under
`customFields` (`{"Customer": "ACME", "Tags": ["urgent"]}`; empty ones are
omitted), plus `statusIsClosed` (the status' own flag: the reliable way to
tell open from closed) and `statusCategory` (`todo` = the default status,
`done` = closed, `doing` = any other; a heuristic, OpenProject has no
categories). `wp list` items are compact (no description). Chain steps with `jq`:

```sh
ID=$(opcli wp create --subject "Spike: cache" -o json | jq -r .id)
opcli wp list --assignee me --project all -o json | jq -r '.items[] | "\(.id) \(.status) \(.subject)"'
```

## Names instead of ids

| Field | Accepted values |
|---|---|
| work package | id (`42`, `#42`), or the project-based identifier the web UI shows (`PROJ-42`, `displayId`), resolved with one request; several, comma- or space-separated, where a command takes several |
| project | id, identifier, (partial) name; `all` in list commands |
| status | name or id; in `wp list` also `open` (default), `closed`, `all` |
| type, priority | name or id |
| users | `me`, `none` (unassign), login, email, (partial) name, id |
| version, category | name (needs the project) or id; `none` clears |
| dates | `YYYY-MM-DD`, `today`, `yesterday`, `tomorrow`, `week`, `month`, `+7d`, `-3d`; `none` clears |
| durations | `1.5`, `90m`, `1h30m`, `PT1H30M` |
| date and time | `"YYYY-MM-DD HH:MM"`, `"tomorrow 9:30"`, `"+2d 16:00"`, `16:00` (today), `+2h`, a date alone (09:00); in the user's OpenProject time zone |

Names are instance-specific and often localised (a Spanish instance may have
no `Task` or `Closed`). Unknown or ambiguous names fail with the list of valid
values: read it and retry, do not guess twice.

## Find out before you write

```sh
opcli project list -o json
opcli type list --project demo-project -o json    # types enabled in the project
opcli status list -o json
opcli priority list -o json
opcli wp allowed 42 --field status -o json        # transitions valid NOW for this WP
opcli wp allowed 42 -o json                       # every field with a finite list of values
opcli wp fields --project demo-project --type Task -o json   # fields of a new WP: names, types, required, values
opcli wp fields 42 --custom -o json               # custom fields of this WP and what they accept
opcli project assignees demo-project -o json      # who can be assigned
opcli project categories demo-project -o json
opcli version list --project demo-project -o json
opcli time activities --wp 42 -o json             # activities valid for time on this WP
opcli role list -o json
opcli user list --search jane -o json             # also --kind group|placeholder|all, --project
opcli user get me -o json
```

Status changes are constrained by workflows (type × role): always check `wp
allowed --field status` before `--status`.

## Read

```sh
opcli wp list --assignee me --project all -o json          # my open work, everywhere
opcli wp list --project demo-project --type Bug --status all --max 100 -o json
opcli wp list --search "login timeout" -o json             # full text: subject, description, comments
opcli wp list --status "In progress,On hold" --sort dueDate:asc -o json
opcli wp list --author me --responsible none --priority High -o json
opcli wp list --version "v1.2" --project demo-project -o json
opcli wp list --parent 42 -o json                          # direct children
opcli wp list -p programme --subprojects --status all -o json   # a project and all its subprojects
opcli wp list --project demo-project --field "Customer=ACME" --field "Billable=yes" -o json
opcli wp list --project demo-project --field "Area=Backend,Ops" --field "Due to customer=" -o json   # "NAME=" = empty
opcli wp list --updated-after -7d --status all -o json    # also --updated-before
opcli wp list --created-after month --created-before today -o json
opcli wp list --due-before today -o json                  # overdue (open); also --due-after
opcli wp list -p all --closed-after 2026-09-01 --closed-before 2026-09-30 -o json   # + closedAt
opcli wp list -p all --status all --max 0 -o json         # everything
opcli wp list --filter '[{"dueDate":{"operator":"<t+","values":["7"]}}]' -o json
opcli wp list --query-id 12 -o json                        # a saved query (see query list)
opcli wp list --max 50 --page 2 -o json
opcli wp get 42 -o json                    # description, relations, children, attachments
opcli wp get 42 --activities -o json       # + comments and change history
opcli wp activities 42 --comments-only -o json
opcli wp relation list 42 -o json
opcli wp watcher list 42 -o json
opcli wp attachment list 42 -o json
opcli wp attachment download 15 --stdout   # read a text attachment
opcli wp attachment download 15 --dest /tmp/report.pdf
opcli query list --project demo-project -o json
opcli notification list --reason mentioned -o json         # unread; --all includes read
opcli notification list --project demo-project --all --max 100 -o json
opcli reminder list -o json                                # my active reminders
opcli time status -o json                                  # is a timer running?
```

- `wp list` defaults: open work packages, the configured project (else every
  project), 50 results, most recently updated first. `--max 0` fetches all.
  Flags combine with AND; `--query-id` ignores the other filters; a manually
  sorted query (a board column) keeps its manual order, every page included.
- Whether `--project X` also returns its subprojects' work packages depends
  on an instance setting ("display subprojects work packages"), so do not
  rely on it. `--subprojects` always includes every project below X, at any
  depth (one extra request), whatever the setting; it needs a project, not
  `all`. "Below" follows the parent links, the tree the web UI shows: a
  project the server keeps below X by mistake without a parent link to it is
  left out, with a warning on stderr. There is no reliable way to exclude subprojects: check `project`
  in the items with `jq`. `--field` and `--version` names resolve in X:
  versions shared with the subprojects work.
- `--field NAME=VALUE` filters by any field by its name, custom fields
  included: text matches by "contains", lists, users and versions by name,
  booleans `yes`/`no`, dates as usual. It needs a project. OpenProject cannot
  filter by user or version custom fields, nor by custom fields not marked as
  filters (`Cf N filter does not exist`): filter by something else and check
  `customFields` with `jq`.
- Date flags take the usual dates (`2026-09-01`, `today`, `week`, `month`,
  `-7d`) and both ends are inclusive. `--due-*` also matches a milestone's
  date.
- OpenProject has no close date: `--closed-after/--closed-before` imply
  `--status closed` (unless you give statuses), read the history of every
  candidate (one request each: those updated since `--closed-after`) and keep
  the ones whose last close (entry into a closed status) is in range, adding
  `closedAt` (UTC). Not with `--page`.
- `--max 0` reads 1000 per page, several pages at once; tens of thousands of
  work packages take minutes. It pages in creation order (updates made
  meanwhile would otherwise make work packages jump pages and get lost) and then applies
  `--sort` locally for id, updatedAt, createdAt, startDate, dueDate and
  subject; if fewer than `total` come back it warns on stderr. If the server fails to render a page (HTTP 5xx,
  typically a type whose form configuration is broken), opcli re-reads it by
  id and warns on stderr (`opcli: warning: …`) with what it skipped; a
  type whose schema fails keeps its custom fields as `customFieldN`, also
  warned. stdout stays valid JSON: check stderr before trusting a total.
- `--filter` takes raw API filters for anything without a flag (watchers,
  relative dates…): `opcli help filters` lists operators and names.
- Work packages are `#42` in OpenProject's UI, or `PROJ-42` on instances with
  project-based identifiers; pass any of `42`, `#42` or `PROJ-42` (case does
  not matter). The project-based one costs a request to find the numeric id,
  once per run, and is not found on instances without them: use the id there.
  `-o json` carries both, `id` and `displayId` (`wp list` included; absent
  on instances without project-based identifiers).

### Flow: throughput and cycle time

```sh
opcli wp flow -p demo-project -o json                    # closed in the last 30 days
opcli wp flow -p all --since 12w --type Task -o json
opcli wp flow -p programme --subprojects --since 4w -o json   # the whole project tree
opcli wp flow -p demo-project --since 2026-07-01 --until 2026-09-30 -o json
opcli wp flow -p demo-project --start-status "In progress" --assignee me --list
```

`wp flow` measures the work packages closed in the period (`--since`, default
`30d`; also `12w` or a date; `--until`, default today): those whose current
status is closed and that entered it (the final run of closed statuses)
within the period. JSON: `throughput`; `weekly: [{week (Monday), count,
partial?}]`; `cycleTime` and `leadTime`: `{count, p50, p85, max}` in calendar
days (cycle: first entry into a start status → close; lead: creation →
close); `statuses: [{name, days, share (%), perWP: {count, p50, p85, max}}]`,
where the cycle time went; `workPackages: [{id, subject, type, project,
status, assignee, created, started?, closed, cycleDays?, leadDays, url,
history: [{status, entered, left?, days?}]}]`, every status the work package
went through with entry and exit (UTC; the last one has no `left`). Start
statuses default to the `doing` ones; `--start-status` picks others. Closed
without a start status: throughput only. Statuses are read from each work
package's activities whatever the user's language. `--list` lists the work
packages in text output.

### Changes: what happened in a period

```sh
opcli wp changes -p demo-project -o json                      # the last 7 days
opcli wp changes -p programme --subprojects --since 4w -o json
opcli wp changes -p demo-project --since 2026-11-01 --until 2026-11-15 --kind comment,field
opcli wp changes 42 43 --since 30d
```

`wp changes` reads the activity history of the work packages updated in the
period (`--since`, default `7d`; also `4w` or a date; `--until`, default
today) and lists `events`, oldest first, one per thing that happened:
`kind` is `created`, `comment` (with `comment`, the Markdown) or `field` (one
per field changed: `field` is the label as OpenProject shows it, in your
language, custom fields by name; `from` absent when it was empty, `to`
absent when it was cleared). The description has no values, only `diff`,
the web page with the change; a change OpenProject words differently keeps
its wording in `text`. `at` is UTC. It takes the `wp list` filters (status
defaults to all) or ids; `--kind` keeps only some kinds. One request per work
package: long periods on busy projects take a while. To leave out your own
changes, filter `user` with `jq`.

### Export to Markdown files

```sh
opcli wp export 42                                          # one WP to stdout
opcli wp export -p demo-project --status all --dir notes/   # one file per WP
opcli wp export -p programme --subprojects --status all --dir wp --name id --links wikilink
opcli wp export -p demo-project --dir wp --map wp-map.yaml --set "team=Backend"
opcli wp export -p demo-project --dir wp --comments 5 --exclude-comment 1234
opcli wp export -p demo-project --dir wp --attachments all   # every attachment, locally
opcli wp export -p demo-project --dir wp -o json | jq '.gone'
```

`wp export` writes work packages as Markdown: YAML frontmatter with their
fields, the description as the body and, with `--comments N`, the last N
comments (`-1` = all; one request per work package; `--exclude-comment`
skips activity ids, e.g. a comment that carries a secret). It takes the
filters of `wp list` or ids, and exports every match (`--max 0` by default),
open ones unless `--status` says otherwise; ids alone imply any status and
project.

- `--dir` writes `<id>-<subject>.md`, or `<id>.md` with `--name id`. A
  work package whose subject changed has its file **renamed**, not
  duplicated; an unchanged one is not rewritten. Without `--dir`, exactly
  one work package goes to stdout.
- **Nothing is deleted.** `DIR/.export.json` records the filters, the name
  mode and `{id, file, updatedAt}` per work package; `gone` in the result
  lists the work packages of the previous export this one left out (closed,
  moved, deleted). Deal with their files yourself.
- Frontmatter types: ids and numbers are numbers, dates `YYYY-MM-DD`,
  `createdAt`/`updatedAt` local `YYYY-MM-DDTHH:MM` (OpenProject time zone),
  durations hours as numbers, `version` (not `targetVersions`), lists as
  YAML lists; empty fields are left out. Default fields: `id displayId subject type
  status statusIsClosed priority project assignee responsible author version
  parent startDate dueDate estimatedTime remainingTime spentTime
  percentageDone storyPoints createdAt updatedAt url customFields` (custom
  fields nested by name).
- `--map FILE` picks, orders and renames fields and flattens custom fields;
  `set:` and `--set KEY=VALUE` add constants (numbers and booleans stay so):

  ```yaml
  set: {kind: wp, generated: true}
  fields:
    id: id
    subject: title
    parent: parent
    customFields.Customer: customer
  ```

- `lists:` in the map builds list properties from fields (lists are
  merged, empty values skipped), e.g. Obsidian aliases so `[[PROJ-12]]`
  finds the file:

  ```yaml
  lists:
    aliases: [displayId]
  ```

- `--links wikilink` writes `parent` as `"[[<parent's file name>]]"`.
- File names and wikilinks use the numeric id, never `displayId`: the
  project-based identifier changes when a work package moves to another
  project, the id does not.
- The body is clean Markdown: the HTML the editor stores (tables, `<br>`,
  `<p>`, `<strong>`, links, images, `<details>`) is converted (tables to GFM,
  a `<details>` summary to a bold line), except inside code; mentions become
  `@Name`.
- **Attachments** (`--attachments`, with `--dir`): `images` (default)
  downloads the attachments the description and comments show into
  `DIR/attachments/<id>-<name>` and links them relatively; `all` also
  downloads every attachment of each work package and lists them under an
  Attachments section; `none` leaves server links (they need a session).
  Files already there with the same size are not downloaded again; one that
  fails stays a server link, with a warning on stderr. They are the
  customer's files: mind where `DIR` is.
- One way only: editing the files changes nothing in OpenProject.

## Markdown, images and files

Descriptions and comments are **Markdown**, stored as is: no conversion, no
flag. For long text use a file or stdin instead of a quoted argument; every
text flag has a `-file` twin that accepts a path or `-`:

```sh
opcli wp create --subject "Crash on save" --type Bug --description-file bug.md
git log -1 --format=%B | opcli wp comment 42 --body-file -
```

**Images**: a local image in the Markdown, `![alt](shot.png)`, is uploaded as
an attachment of the work package and the link is rewritten to
`/api/v3/attachments/<id>/content`, so it renders. Relative paths resolve
against the Markdown file (`--description-file`, `--body-file`,
`--comment-file`), or the working directory for inline text and stdin.
Remote URLs, images inside code and absolute paths that do not exist locally
are left alone. Every file is checked before anything is written; a missing
relative path or two different files with the same name are an error.
Re-sending the same text does not attach an image again (same name and size).

**Files**: `--attach` (repeatable) on `wp create` and `wp update`. On create
the files are uploaded first and claimed by the new work package in the same
request: a failed upload leaves no half-made work package, and a rejected
create deletes the files it uploaded. JSON output lists
what was sent in `uploaded[]` (`reused: true` when it was already attached).

## Write

```sh
opcli wp create --project demo-project --subject "Fix login" --type Bug --priority High --assignee me
opcli wp create --subject "Write docs" --due-date +7d --estimate 4h --description-file spec.md --attach mock.png
opcli wp create --subject "Rollout" --start-date 2026-11-02 --due-date 2026-11-06 --version "v1.2" --category Backend
opcli wp create --subject "Spike" --responsible jane --status "In progress" --notify=false
opcli wp update 42 --status "In progress" --assignee me
opcli wp update 42 --status Closed --comment "Fixed in v1.2"
opcli wp update 42 --assignee none --version none --due-date none
opcli wp update 42 --subject "New title" --estimate 6h --remaining 2h --percent-done 60
opcli wp move 42 --to other-project --type Feature    # see Moving: children move too
opcli wp create --subject "Onboarding" --field "Customer=ACME" --field "Area=Backend" --field "Billable=yes"
opcli wp update 42 --field "Tags=urgent,customer" --field "Points=8" --field "Due to customer=+14d"
opcli wp update 42 --field "Customer="               # clear a custom field
opcli wp update 42 --status Closed --dry-run         # validated by the server, nothing written
opcli wp update 42 --description-file new.md --comment-file why.md
opcli wp update 42 43 44 --version "Sprint 7" --notify=false --dry-run   # same change on several
opcli wp remind 42 --at "tomorrow 9:00" --note "Call the customer"
opcli wp comment 42 --body "Deployed to staging"
opcli wp comment 42 --body "@jane can you review the migration?"
opcli wp comment 42 --body "Customer budget is tight" --internal
opcli wp comment 42 --body-file imported.md --notify=false   # nobody notified, mentions included
opcli wp comment-edit 1234 --body "Deployed to production"
opcli wp relation add 43 --type follows --to 42 --lag 2
opcli wp relation add 43 --type relates --to 30 --description "same root cause"
opcli wp watcher add 42 --user jane
opcli wp watcher remove 42 --user jane
opcli wp attachment upload 42 --file build.log --description "CI output"
opcli notification read 99
opcli notification read --all
```

- `wp update` only sends the flags you pass. Lock versions are handled (one
  automatic retry on a concurrent edit). The fields go in one request: if
  OpenProject rejects one, none changes; `--comment` is posted after it.
- `wp update` with **several ids** (`42 43 44` or `42,43`) applies the same
  change to each in turn, each validated on its own. If any fails, the error
  names those that failed and why and those that were updated: nothing is
  rolled back. Dry-run it first.
- `wp remind` sets a **personal reminder**: OpenProject notifies only you at
  that time. One active reminder per work package: setting another moves it
  (`replaced: true`). The time must be in the future. `reminder delete <id>`
  cancels it.
- New work packages without `--type` get `default_type` from the config, else
  the project's default type. `--project` falls back to the configured one.
- `--notify` is on by default for create/update: pass `--notify=false` for
  bulk or scripted changes so nobody gets a flood of emails.
- **Custom fields** go by the name the UI shows: `--field NAME=VALUE`,
  repeatable. `opcli wp fields` lists the names, types, whether they are
  required and the allowed values (and the instance's help text for each).
  Values are converted by type: lists and multi-lists by option name
  (`"Tags=a,b"`), users like `--assignee`, versions by name, numbers (`3,5` or
  `3.5`), booleans (`yes`/`no`, `true`/`false`, `sí`), dates and durations in
  the usual formats; `"NAME="` clears. A raw JSON value (`[…]`, `{…}`) is
  sent as is. `--fields` merges raw JSON into the request with API keys
  (`customField3`); prefer `--field`.
- **Every create and update is validated by the server first** (its form
  endpoint), before any file is uploaded: a status the workflow does not allow
  from the current one, a missing required field or a value that is not
  allowed fails with `the server would reject this, nothing was written` and
  the allowed values. Read them and retry with one of them.
- **`--dry-run`** on any write prints the requests it would send and sends
  none; reads and that server-side validation still run, so a clean dry run of
  `wp create`/`wp update` means the server would accept it. Show it to the
  user before a write they have not confirmed in detail. Files are listed,
  not uploaded.
- **Mentions**: `@login` in a description or comment becomes a real mention
  that notifies the user; a plain "@name" in OpenProject notifies nobody. It
  also accepts a first name, last name or full name without spaces when it
  names exactly one user (only admins can see logins). What matches nobody,
  or more than one user, is left as typed and listed in
  `unresolvedMentions`: fix the name and edit the text, or tell the user.
  `@` inside code and in email addresses is left alone.
- `--internal` (on `wp comment`, and on `wp update` for its `--comment`)
  makes the comment visible only to roles allowed to see internal comments.
  It needs an Enterprise plan and the project setting; otherwise the server
  says so.
- `wp comment-edit` takes the **activity** id from `wp activities`. Comments
  cannot be deleted through the API.
- `wp relation add 43 --type blocks --to 42`: #43 blocks #42. Types: relates,
  duplicates, duplicated, blocks, blocked, precedes, follows, includes,
  partof, requires, required. Parent/child is not a relation: use `--parent`.

### Epics and hierarchies

An epic is just a type; the hierarchy is the `parent` field:

```sh
EPIC=$(opcli wp create --subject "SSO" --type Epic --description-file epic.md -o json | jq -r .id)
opcli wp create --subject "SAML login" --parent "$EPIC"
opcli wp update 57 --parent 42            # move under #42; --parent none detaches
opcli wp list --parent 42 --status all -o json
```

### Moving to another project

OpenProject moves **every descendant** with a work package (children,
grandchildren, even those living in a third project), and does not check
them. `wp move` makes that a choice and shows what it costs:

```sh
opcli wp move 42 --to other-project --with-children --dry-run -o json | jq '.items[] | {moved, warnings}'
opcli wp move 42 --to other-project --with-children      # all of them go
opcli wp move 42 --to other-project --keep-children      # children stay, still attached to #42
opcli wp move 42 43 --to other-project --keep-children --version none --assignee none
```

- With descendants and neither flag it refuses, naming how many.
- The moved work package goes through the form: a type not enabled in the
  target, a version it cannot see or an assignee who is not a member there
  fails before any write. Fix it in the same call with `--type`,
  `--version`, `--category`, `--assignee`, `--responsible`.
- `warnings` (with `--with-children`) are what the server does to the
  descendants without asking: versions the target cannot see and categories
  are **cleared**; types not enabled there and assignees or accountables
  who are not assignable members are **kept** as they are.
- `--keep-children` detaches the direct children, moves, and attaches them
  back (quietly, also if the move fails). Their own project, version and
  descendants do not change.
- `wp update --project` moves too, but drags every descendant without
  asking or warning: prefer `wp move`.

## Time

```sh
opcli time log --wp 42 --hours 1h30m --activity Development --comment "Code review"
opcli time log --wp 42 --hours 2 --date yesterday
opcli time log --wp 42 --hours 45m --user jane            # on behalf of others: needs permission
opcli time list -o json                                   # mine, this week
opcli time list --from month --group-by project -o json   # also day, wp, activity, user
opcli time list --from 2026-09-01 --to 2026-09-30 --user all --project demo-project -o json
opcli time list --wp 42 --user all --from -365d -o json
opcli time update 15 --hours 2h --comment "Review + fixes"
opcli time update 15 --wp 43 --date 2026-10-09 --activity Testing
opcli time start 42 --activity Development --comment "Code review"   # timer
opcli time status -o json
opcli time stop                                           # logs the elapsed time
opcli time stop --hours 1h15m --comment "Review + fixes"  # or a different amount
```

`--activity` is required by some instances; the valid ones depend on the
project (`time activities --wp <id>`). `time list` returns the hour total.
`time log` and `time update` are validated by the server before writing.

The **timer** is the one the web UI shows: one per user at a time.
`time start` refuses while another runs (it names it); `time stop` turns it
into a time entry with the elapsed time rounded to the minute, or `--hours`.

### Work done but never planned or logged: backfill

`wp backfill` records it in one call: creates the work package (`--subject`)
or reuses one (`--wp`), sets the real start/finish dates (`--from`/`--to`),
spreads `--hours` over the instance's working days (or logs
`--hours-per-day`), applies `--status` last and adds an audit comment with
`--reason`. Always run it first with `--dry-run` and show the plan.

```sh
opcli wp backfill --project demo-project --subject "Hotfix broker" --type Bug --assignee jane --from 2026-09-14 --to 2026-09-18 --hours 12h --activity Development --status Closed --dry-run
opcli wp backfill --wp 42 --from -10d --to -8d --hours-per-day 2h --reason "Done during the incident" --dry-run
opcli wp backfill --wp 42 --from 2026-09-20 --to 2026-09-21 --hours 4h --include-weekends --user jane --comment "On-call"
opcli wp backfill --subject "Audit" --description-file audit.md --parent 40 --estimate 8h --from -3d --hours 6h --reason-file why.md --notify
```

Time goes to `--user`, else the assignee, else you. The creation date of a
work package cannot be changed through the API: reports must filter on
start/finish dates or the time entries' date.

## Meetings

A meeting has a start, a duration, a location, participants, a state and an
agenda. OpenProject does not create the video call: create it in Google Meet
or Teams and put the link in `--location`.

```sh
opcli meeting list --when upcoming --participant me -o json
opcli meeting list --project demo-project --when past --max 10 -o json
opcli meeting get 7 -o json                 # participants, agenda items, outcomes
MID=$(opcli meeting create --project demo-project --title "Sprint review" --start "2026-10-20 10:00" --duration 45m --location https://meet.google.com/abc-defg-hij --participant jane,john -o json | jq -r .id)
opcli meeting agenda add "$MID" --title "Release status" --duration 10m --presenter jane --notes-file status.md
opcli meeting agenda add "$MID" --wp 42 --duration 5m      # discuss a work package
opcli meeting agenda update 37 --title "Release status and risks" --duration 15m --presenter none --notes "Moved to Friday"
opcli meeting agenda update 38 --wp 43
opcli meeting update "$MID" --state open --notify          # publish it and email the participants
opcli meeting update "$MID" --title "Sprint 7 review" --start "2026-10-21 10:00" --participant ana --remove-participant john
opcli meeting update "$MID" --state in_progress            # needed before recording outcomes
opcli meeting outcome add 37 --notes "Release moves to Friday"
opcli meeting outcome add 37 --wp 51 --notes "Jane prepares the migration"   # follow-up WP
opcli meeting update "$MID" --state closed
```

- You are added to the participants of a meeting you create; `meeting update
  --participant` adds and `--remove-participant` removes.
- States: `draft` (new meetings) → `open` → `in_progress` → `closed`, or
  `cancelled`. Outcomes can only be recorded `in_progress`; a closed meeting's
  agenda cannot change. `--notify` emails the participants about that change.
- `meeting create` and `meeting update` are validated by the server first.
- Agenda item and outcome ids come from `meeting get`. A follow-up work
  package is created with `wp create` first, then linked with `outcome add --wp`.

## Boards

```sh
opcli board list -p demo-project -o json
opcli board get "Kanban" -p demo-project -o json            # columns left to right, cards in board order
opcli board get 12 --column "In progress" --max 0 -o json   # one column, every card
opcli board get 12 --counts                                 # cards per column only
opcli board create -p demo-project --name "Kanban" --attribute status --columns "New,In progress,Closed"
opcli board create -p demo-project --name "Ideas" --attribute free --columns "Later,Now"
opcli board update 12 --name "Team kanban"
opcli board column add 12 --value "On hold" --position 3    # a status, user, version... of the board's attribute
opcli board column add "Ideas" -p demo-project --name "Someday"   # a list, in a free board
opcli board column move 12 --column Closed --position 4
opcli board column rename "Ideas" --column Later --name Backlog
opcli board card move 42 --board 12 --to "In progress" --top      # changes the status
opcli board card move 42 -b 12 --before 57                        # reorder inside its column
opcli board card add 42 -b "Ideas" -p demo-project --column Now --bottom
opcli board card remove 42 -b "Ideas" -p demo-project
```

A board is either **by attribute** (`kind: action`; `attribute` is status,
assignee, version, subproject or subtasks): each column is one value of that
field, its `value` the value's id, and a card sits in the column of its
value; or **free** (`kind: free`): columns are lists you fill by hand. A
board is found by id or name (`--project` narrows the name search; partial
names work when unambiguous); a column by name or position (1 = leftmost).

- `board get` lists each column's cards in board order: those placed by hand
  first (`position`), then the rest by id, as the web shows them. Every card
  is read to order it; `--max` (default 50, `0` = all) only caps the list,
  `total` counts them all; with `--counts`, `cards` is `[]`. `cards` and
  `filters` are always lists, empty when there is nothing. `filters` are
  board-wide filters, on top of each column's. `project` appears on a card only when it is not the board's.
- **`board card move`** is dragging a card. In a board by attribute, `--to`
  another column changes the field to the column's value through `wp
  update`, with the same server-side validation: a status the workflow does
  not allow fails listing the allowed ones, so check `wp allowed <id> --field
  status` first; `--notify=false` for quiet changes. In a free board the card
  leaves its list (`--from` when it is in several) and joins the target;
  off every list, `--to` just adds it. `--top`, `--bottom`, `--before <id>`
  or `--after <id>` place it in the target column; without them it lands
  where the board puts new cards (last). Reordering inside a column needs one
  of them. JSON: `changed` is the field written and `value` its new id;
  `position` is the card's place in the column, 1 = top.
- `board card add` and `board card remove` only work on free boards (in a
  board by attribute, a card's column is its field). Removing takes the card
  off the list; the work package is untouched.
- `board create --attribute` is required: status, assignee, version,
  subproject, subtasks or free. `--columns` takes values of the attribute
  (status names, users, version names, subprojects, parent work package ids)
  or list names. Without it you get what the web creates: the default status,
  the open versions of the project, one free list, or no columns.
- Every column has a hidden query of its own, created and deleted with it;
  its manual order is the card order. If a write fails halfway, opcli deletes
  the queries it created, and warns with their ids when it cannot.
- Every write takes `--dry-run`. `board delete` and `board column remove`
  are destructive (`--yes`): removing a column loses its card order, never
  the work packages.

## Apply: make OpenProject match a manifest

For syncing a plan or another tracker into OpenProject, repeatably: a YAML
manifest says what should exist, `apply` creates or updates what differs,
and a second run changes nothing.

```sh
opcli apply -f manifest.yaml --dry-run                 # the plan and every problem
opcli apply -f manifest.yaml                           # writes, notifications off
opcli apply -f manifest.yaml --prune Rejected --dry-run
opcli apply -f manifest.yaml --dry-run -o json | jq '.problems'
```

```yaml
adopt_from: [OLD]                # projects with "[KEY] …" replicas to adopt
projects:
  - identifier: WEB              # matched by identifier
    name: Website
    parent: CUSTOMER
    status: on_track
    description: …
    versions: [{name: Phase 1, start: 2026-11-16, end: 2027-02-01}]
work_packages:
  - key: WEB-12                  # external key: no spaces or "]"
    project: WEB
    type: Task
    subject: Design              # written as "[WEB-12] Design"
    parent: WEB-1                # another entry's key
    version: Phase 1
    start: 2026-11-16
    due: 2026-12-01              # milestones: due only (sent as their one date)
    assignee: jane@example.com   # also responsible (accountable)
    status: In progress
    priority: High
    estimate: 16h
    percent_done: 40
    description: …
    follows: [WEB-10, {key: API-3, lag: 2}]
    fields: {Customer: ACME}
    comments:                    # added once each, never edited
      - ref: Tracker WEB-12 · comment 77 · Ann · 2026-11-02   # identifies it
        aliases: ["2026-11-02 10:07 (Tracker)"]   # marks another tool left
        body: Text in Markdown
    owns: [subject, description, start, due]
```

- **Matching**: the key lives at the start of the subject, `[KEY] subject`;
  apply writes it, and the next run finds the work package by it. Nothing
  to set up in OpenProject (no custom field). Write `subject` without the
  prefix (it is added; one already there is not doubled). A `[KEY]` work
  package in an `adopt_from` project (a replica made by another tool) is
  **adopted** and moved instead of creating a duplicate. Two work packages
  with the same key, in the manifest's projects or among the replicas, are
  a problem: fix them by hand, apply never guesses. Whoever renames a work
  package in the web must keep the prefix, or the next run creates a new
  one (visible as an unexpected `create` in `--dry-run`). `key_field` from
  older manifests is ignored with a warning.
- **Ownership**: on create everything is written. On update only the fields
  in `owns` (default: `subject`, `description`, `type`, `parent`,
  `version`, `project`); a difference in any other field is listed under
  `ignored`, so a re-plan that is not owned does not get lost silently.
  Custom fields go in `owns` by name. A different `project` moves the work
  package; its children only move if they are entries too: the others stay
  where they are, still attached (as `wp move --keep-children`).
- **Problems** (`kind`): `web` is something only the web UI fixes (a type
  not enabled in the project),
  `manifest` is the file (unknown keys, a parent or `follows` key that
  matches nothing), `server` is a value the server's form rejects (a
  required field without value, an assignee who is not a member, a workflow
  transition). Without `--dry-run` any problem stops apply before it writes.
  Moving a work package needs its assignee and accountable to be members of
  the target project.
- Projects the manifest creates get the types active in new projects (a
  `warning` names any other); their work packages are validated once the
  project exists, so a run can stop there: fix it and run apply again.
  What was written is matched by its key.
- **Comments** are append-only: each is posted as `*ref*` and its body, and
  a comment of the work package that contains its `ref` or one of its
  `aliases` counts as already there, so a rerun adds none. They are never
  edited or deleted; `comments` in the plan lists only the ones to add.
- Order: projects (parents first), versions, work packages (parents
  first), `follows` relations, comments, `--prune`. `--prune STATUS` moves keyed work
  packages of the manifest's projects that are no longer entries to that
  status (with validation of the workflow); only keys with the same prefix
  as the manifest's (`ENOGV8-` for `ENOGV8-4298`), so a subject such as
  `[URGENT] …` is never taken for a key. `--notify` turns notifications
  on.
- Not handled by apply: categories, memberships, archiving (`membership
  add`, `project update --archive`), editing comments, deleting anything.

### From Jira

`manifest from-jira` turns Jira issues (the JSON of the `jira8` CLI) into a
manifest: one entry per issue keyed by the issue key, so the replicas of an
older sync are adopted and a rerun changes nothing. It reads files only.

```sh
for k in $(cat keys.txt); do jira8 issue view "$k" --markdown -o json; done > issues.json
opcli manifest from-jira issues.json --map map.yaml --out manifest.yaml
opcli apply -f manifest.yaml --dry-run
opcli manifest from-jira issues.json --map map.yaml --owns subject,description,type,parent,project --out manifest.yaml
```

```yaml
adopt_from: [ABC]                 # projects with "[ABC-n]" replicas
project: ACME                     # default target
place:                            # first match wins
  - under: ABC-42                 # an epic (or any issue) and everything below it
    project: ACME-WEB
  - jira_project: OPS
    project: ACME-OPS
epic_link_field: customfield_10001   # the instance's Epic Link field
types: {Story: User story, Sub-task: Task}       # not mapped: same name
statuses: {Done: Closed, "To deploy": Closed}
priorities: {Major: Normal}       # only when given
users: {jdoe: jane@example.com}   # Jira username or email; else the Jira email
fields: {Bug: {"Detected on": created}}   # per type: custom field ← Jira field
link: "Jira: [{key}]({url})"
comment_ref: "Jira {key} · comment {id} · {author} · {date}"
comment_aliases: ["{time} (Jira)"]   # how an older sync marked copied comments
owns: [subject, description, type, parent, project, status]
```

- Input: `jira8 issue view --markdown -o json` objects (one, an array, or
  several one after another). Without `--markdown` the Jira markup is
  copied as it is.
- `parent` is the sub-task's parent, else the Epic Link. `under` rules
  follow that chain inside the input, so put the epic in the input too.
  An issue no rule places and no default `project` is an error that names it.
- Unassigned issues get `assignee: none`. Dates are the Jira date
  (`created` → `2026-11-05`). Attachments are not copied: an image of one
  becomes a link to it in Jira, and the description ends with `link`.
- Default `owns`: apply's default plus `status` and `assignee`, so Jira
  decides them while it is the source. After the cutover generate with an
  `--owns` without the team's fields, or the next run puts Jira's back.
- A comment's `ref` is its attribution line; `{time}` is `YYYY-MM-DD HH:MM`
  in Jira's own offset, for matching comments an older sync copied.
- Not converted: issue links, worklogs, watchers, labels, components.

## Projects, versions, members

```sh
opcli project get demo-project -o json
opcli project snapshot programme -o json | jq -r '.projects[].path | join("/")'   # the tree, deterministic
opcli project list --search web --archived -o json
opcli project list --filter '[{"active":{"operator":"=","values":["t"]}}]' -o json
opcli project create --name "Website" --identifier website --parent platform --public --description-file about.md
opcli project update website --status at_risk --status-explanation "Vendor late"
opcli project update website --status-explanation-file status.md
opcli project update website --name "Website 2" --identifier website-2
opcli project update old-stuff --archive
opcli version create --project website --name "v1.2" --start-date today --end-date +14d --status open --sharing none
opcli version update 8 --status closed --description "Released"
opcli membership list --project website --user jane -o json
opcli membership add --project website --user jane --roles "Member,Reader" --message "Welcome"
opcli membership add --project website --user devs --roles Member --notify=false   # no emails
opcli membership update 31 --roles Reader --notify=false
```

`membership add` and `membership update` email the member (every user of a
group) by default; pass `--notify=false` for bulk changes. `--message` adds a
custom text to that email and cannot go with `--notify=false`.

`project snapshot` reads a project, every subproject below it and the
versions each one defines, as one document: projects sorted by id, each with
`path` (identifiers from the root) and its `versions` (sorted by id; a shared
version appears only under the project that defines it). Nothing in it comes
from opcli (no timestamps of its own), so the same server state gives the same
bytes: commit or diff it to see what changed in the tree. Work packages are
not in it: `wp export` covers them. A project the server lists below the root
whose parent links do not reach it is left out with a warning on stderr. Text
output is an indented tree.

## Wiki

OpenProject's API has no wiki (only a page's title and attachments), so the
`wiki` commands drive the **web UI**: they log in with `OPENPROJECT_USERNAME`
and `OPENPROJECT_PASSWORD` (the API key does not open it). If they are not
set, tell the user; never ask for the password in the chat. The session
cookie is kept in the user's cache directory and reused until it expires,
so a script logs in once.

```sh
opcli wiki list -p demo-project                          # the tree (text: indented titles with slugs)
opcli wiki get deploy-guide -p demo-project              # text output = the Markdown alone
opcli wiki get deploy-guide -p demo-project --version 3   # an earlier version
opcli wiki get deploy-guide -p demo-project -o json | jq '{title, version, parent, children}'
opcli wiki create -p demo-project --title "Deploy guide" --text-file deploy.md
opcli wiki create -p demo-project --title "Rollback" --parent deploy-guide --text "# Rollback" -m "first draft"
opcli wiki update deploy-guide -p demo-project --text-file deploy.md -m "Add rollback"
opcli wiki update deploy-guide -p demo-project --title "Deployment guide"   # renames: new slug
opcli wiki update rollback -p demo-project --parent none                  # to the top level
opcli wiki delete old-notes -p demo-project --yes
opcli wiki delete manual -p demo-project --children keep --yes            # subpages move to the top level
```

- Pages are named by their **slug**, the last part of their URL. OpenProject
  derives it from the title, dropping accents and symbols ("Instalación &
  arranque" → `instalacion-and`) and adding `-1` when taken: **titles can
  repeat, slugs cannot**. After `create` or a rename, read the slug from the
  result; never build it yourself. `get` and `update` also accept the page
  URL or a title that names exactly one page; `delete` only the slug.
- `get` returns the Markdown exactly as stored (`text`); in text output it
  prints only that, so it can go straight to a file. `version` is the
  current version number.
- `update` changes only what you pass. Text equal to the current one is not
  saved again (`changed: []`, no new version): re-sending a file is safe.
  `--title` renames the page and its slug, and OpenProject redirects the old
  address and links. `--parent` refuses the page itself or its subpages.
- Local images in the Markdown are uploaded as attachments of the page and
  their links rewritten, as in work packages; on `create` this happens right
  after the page exists (OpenProject merges both saves into one version).
- `delete` of a page with subpages needs `--children keep` or `--children
  delete`; the error lists them.
- Every write takes `--dry-run`: it lists the form submissions it would send
  (`requests`, the form fields as `body`) and, with images, `images`.
- A concurrent edit is detected (`someone changed the page meanwhile`): read
  the page again and reapply the change.
- **Login failures**: a wrong password, a second factor (2FA) or a forced
  password change fail with that reason. Do **not** retry a failed login:
  OpenProject blocks the account's web login, browser included, for 30
  minutes after 20 attempts in a minute (`too many attempts`).
- This works through the web pages of OpenProject 17, not a public contract:
  after an OpenProject upgrade, a form that cannot be read fails with
  `no … form`; tell the user rather than working around it.

## Anything else: the raw API

opcli embeds the OpenAPI spec of API v3. For what no command covers (news,
documents, custom actions…):

```sh
opcli api endpoints news                         # find the endpoint
opcli api describe POST /api/v3/news             # parameters and body fields
opcli api request GET /api/v3/news --query pageSize=5 --flatten -o json
opcli api request POST news --body-file news.json
opcli api describe GET /api/v3/projects --live   # the server's own spec instead
```

Read the contract with `api describe` before a write, and treat POST, PATCH
and PUT as writes: the user must have asked for that change.

## Workflows

Recipes for common requests. Read first, propose, and write only what the user
confirmed.

- **My day**: `wp list --assignee me --project all --sort dueDate:asc --max 100
  -o json`. Flag overdue and due within 3 days, pick 3-5 to focus on, point
  out stale ones (old `updatedAt`). Suggest status changes; do not apply them.
- **Triage #42**: `wp get 42 --activities -o json` + `wp allowed 42 -o json`.
  Check type and priority, what is missing (repro steps, acceptance criteria,
  estimate, dates), propose the next status from the allowed values and an
  assignee, and summarise the discussion. Then `wp update` / `wp comment`.
- **Project status report**: `project get`, open WPs sorted by `dueDate`, and
  WPs updated recently with `--status all --updated-after -7d`; `wp flow
  --since 4w` for throughput and cycle time. Report health, done
  and in progress, overdue and due soon with assignees, risks, next steps.
- **Log my time from free text** ("2h review of the login bug, 1h standup"):
  match each chunk to a WP (my open work first, then `wp list --search`), pick
  an activity from `time activities --wp <id>`, check `time list --from <day>
  --to <day>` for duplicates and days over 10h, show a table, then `time log`.
- **Timesheet review**: `time list --from week --max 0 -o json` (and
  `--group-by day`). Report totals per day and project, missing or short
  days, weekends, vague comments; fix with `time log` / `time update`.
- **Meeting minutes**: `meeting get <id> -o json`; turn the notes the user
  gives you into outcomes per agenda item (`outcome add --notes`), create a
  work package for each action item and link it (`outcome add --wp`), then
  propose closing the meeting. Show the list before writing.
- **Notes or an email into work packages**: search duplicates with `wp list
  --search`, check `type list --project <p>` and `priority list`, draft
  subject (imperative, under 80 chars), type, priority and a Markdown
  description (context; for bugs steps / expected / actual; acceptance
  criteria as a checklist). Split big items into a parent and children.

## Destructive commands

```sh
opcli wp delete 42 --yes                    # children included
opcli time delete 15 --yes
opcli wp relation delete 77 --yes           # ids from 'wp relation list'
opcli wp attachment delete 15 --yes
opcli membership delete 31 --yes
opcli meeting delete 7 --yes                # with its agenda and outcomes
opcli meeting agenda delete 37 --yes
opcli meeting outcome delete 4 --yes
opcli reminder delete 3 --yes
opcli project delete old-stuff --yes        # everything in it
opcli board delete 12 --yes                 # the board and its column queries, not the work packages
opcli board column remove 12 --column "On hold" --yes
opcli wiki delete old-notes -p demo-project --yes   # and its history
opcli api request DELETE work_packages/42 --yes
```

They ask on a terminal. Without one (your case) they fail with exit 1 unless
you pass `--yes`. `--dry-run` shows what would be deleted without asking. Pass it only after the user confirmed that exact deletion:
nothing deleted can be recovered. Removing a watcher is not destructive.

## Not possible with opcli

Say so instead of improvising:

- deleting a comment (the API only allows editing it), changing `createdAt`
  or the author of anything;
- boards by a custom field or other attributes the web may add: `board get`
  shows them, but `board card move` and `board column add` only handle
  status, assignee, version, subproject and subtasks;
- recurring meeting series and meeting sections (reachable with `opcli api
  endpoints meeting`); creating the Google Meet / Teams call itself;
- creating or editing users, groups, roles, types, statuses, custom field
  definitions or workflows (admin settings), enabling a type or a custom
  field in a project, or adding a field to a type's form: read-only or web
  UI;
- filtering by user or version custom fields (OpenProject has no filter for
  them);
- wiki page history lists, protection, menu items and the wiki of a project
  whose wiki module is off (`wiki get --version N` reads old versions).

Some of these are reachable through `opcli api` if the user's permissions
allow it: check `api endpoints` and ask before writing.

## Errors

Errors go to stderr as one line (`Error: …`) and exit 1. Only a wrong flag or
argument also prints the command usage. Lines starting `opcli: warning:` are
not errors: the command finished but lost or degraded something (a page
re-read by id, a skipped work package, custom fields without names). Pass
them on to the user.

- `openproject: HTTP 422: the server would reject this, nothing was written
  (… Allowed: a, b.)`: the form check of a create/update failed; nothing
  changed. Pick one of the allowed values (or fill the required field).
- `field "X": "y" is not allowed; allowed: …` / `unknown field "X" here;
  custom fields: …`: a `--field` name or value; see `wp fields`.
- `openproject: HTTP n: message (details)`:
  - `422` naming a field (`Status is invalid`, `Type is not set to one of the
    allowed values`): check `wp allowed <id>` / `type list --project`;
  - `422` `Assignee is invalid`: the user is not assignable in that project
    (`project assignees`);
  - `409` after the automatic retry: someone else is editing; re-read and retry once;
  - `401` bad key (the hint says so), `403` no permission, `404` may just mean
    the resource is not visible to the user;
  - `429` and `503` are retried automatically.
- `<kind> "x" is ambiguous; available: …` / `no <kind> matches "x"`: pick one
  of the listed names.
- `cannot reach OpenProject at … (check the URL, the network or the VPN)`: the
  server is not reachable from this machine. Do not retry in a loop or touch
  the config; tell the user.
- `no project given and no default project configured`: pass `--project`.
- `outcomes can only change while the meeting is in progress: opcli meeting
  update N --state in_progress`: run that (if the meeting is really being
  held) and retry; adding and deleting outcomes both need it.
- `a timer is already running on #N …`: `time stop` it first (ask the user if
  it is not yours to stop); `no timer is running`: nothing to stop.
- `Date must be in the future` on `wp remind`: the time is past (times are in
  the user's OpenProject time zone).
- `… cannot be undone: pass --yes to confirm`: see Destructive commands.
