# Workflow authoring for agents — API reference (draft)

> For agents that author Dynatrace workflows by calling the Automation API from an
> app function or ad-hoc function, not through dtctl.
> Status: draft. Optimistic locking (CORE-216) is still in progress. The field and
> parameter names below follow the contract in that ticket.

All paths are relative to `/platform/automation/v1`. `{id}` is the workflow UUID.

## The rules

1. **Read once, at the start.** Get the draft one time, when you start the
   change. Its `optimisticLockingVersion` is your **token**. It marks the state
   your change is based on.
2. **Chain the token through your writes.** Every successful write returns a new
   `optimisticLockingVersion`. Store it and send it with your next write. Do
   **not** GET again before you write or deploy. A fresh GET would silently take
   on whatever a human changed in the meantime, and the lock could no longer
   protect their change.
3. **Send the token on every write** as the query parameter
   `?optimistic-locking-version=<token>`. A token left in the body is ignored.
   A write without the parameter is unconditional (last write wins), so never
   leave it out, and never drop it to get past a conflict.
4. **A 409 means someone else changed the workflow.** See [Conflicts](#conflicts).
5. **You hold the id and the token.** Nothing stores them for you. They replace
   dtctl's `--write-id` file write-back.

## Lifecycle

```mermaid
sequenceDiagram
    participant A as Agent
    participant API as Automation API
    A->>API: GET /workflows/{id}/draft (once)
    API-->>A: draft + token T1
    loop edit / validate / test
        A->>API: POST previews (no token, no writes)
        A->>API: PUT /workflows/{id}/draft?optimistic-locking-version=T1
        API-->>A: 200 + token T2 (keep it, no re-GET)
        A->>API: POST /workflows/{id}/draft/run
    end
    A->>API: POST /workflows/{id}/draft/deploy?optimistic-locking-version=T2
    alt nobody else wrote
        API-->>A: 200 (now live)
    else someone wrote in between
        API-->>A: 409 {details.expectedVersion, currentVersion}
        A->>API: GET /workflows/{id}/draft, then reconcile and ask the user
    end
```

### 1. Start

| Situation | Call | Notes |
|---|---|---|
| New workflow | `PUT /workflows/{newUuid}/draft` with the body | Generate the UUID yourself. The body `id` must equal the path id. A 201 response creates an *undeployed* workflow. The response carries the first token. No token is needed to create. |
| Existing workflow with a draft | `GET /workflows/{id}/draft` | Use the body as your working copy and keep the token. |
| Deployed workflow without a draft | `GET /workflows/{id}/draft` returns **404**. Then `GET /workflows/{id}` | Edit the live definition. Workflow and draft share **one** token, so the live GET gives you the right one. Your first draft PUT creates the draft. |

The workflow schema is `WorkflowDraftRequest` in the Automation API's OpenAPI
document.

### 2. Validate without writing (optional, no token)

| Check | Call | Body |
|---|---|---|
| Event trigger | `POST /event-triggers/validate` | `{"triggerConfiguration": <trigger.eventTrigger.triggerConfiguration>}`. An invalid trigger is a 200 response with `valid: false`. |
| Schedule | `POST /schedules/preview` | `{"schedule": <schedule>}`. The response lists `nextExecutions`. |
| Expression | `POST /expressions/preview` | `{"expression": "...", "workflow": <whole draft>, "task": "<name>", "context": {"input":…, "event":…, "taskResults":{…}}}`. `task` and `context` are optional. |

These calls read and write nothing, so they never touch the token.

### 3. Save the draft

```
PUT /workflows/{id}/draft?optimistic-locking-version=<token>
→ 200 { ..., "optimisticLockingVersion": "<new token>" }
```

Send the whole definition (a PUT replaces it). Read-only fields from the GET
(`optimisticLockingVersion`, `modificationInfo`, `lastExecution`) can stay in
the body. The server ignores them. Saving the draft does not change the live
workflow, its `version` or its history.

### 4. Test-run the draft

```
POST /workflows/{id}/draft/run   { "input": {...} }
```

This runs the draft without deploying it. Draft runs are always monitored, so
don't send `monitor`. Poll `GET /executions/{executionId}` and
`GET /executions/{executionId}/tasks`. A run does not change the token.

### 5. Deploy

```
POST /workflows/{id}/draft/deploy?optimistic-locking-version=<token from your last write>
```

Use the token from your **last write**, not from a GET right before the deploy.
Any user write since then makes the deploy fail with a 409. That covers a change
to the draft, a change to the live workflow, a trigger toggle or a throttle
reset. When the deploy fails, nothing is deployed and the draft stays. Get the
user's confirmation before you deploy: the deploy replaces the live workflow.

### Delete

`DELETE /workflows/{id}/draft?optimistic-locking-version=<token>` discards the
draft. **On an undeployed workflow, this deletes the whole workflow.**

## Conflicts

```json
409 { "error": { "code": 409, "message": "The workflow was modified by someone else.",
  "details": { "expectedVersion": "3f9c1b2e", "currentVersion": "a52c09d7" } } }
```

When you get a 409:

1. Do **not** retry the same body with `currentVersion`. That overwrites the
   other person's change, the same as an unconditional write.
2. `GET /workflows/{id}/draft` again (or `GET /workflows/{id}` on a 404) to get
   the current definition and token.
3. Re-apply **your** changes on top of the current definition. Don't put your
   old copy back.
4. If your changes overlap theirs, or you can't merge cleanly, show the user the
   difference and ask before you write.
5. Write again with the new token.

A change to the live workflow, such as a trigger toggle, also rejects your next
draft write, even when the draft itself is the same. Handle it the same way:
re-read, re-apply, retry.

## Pitfalls

- **Token handling:** the token is an opaque string. Store it and return it
  unchanged. Don't parse it or compare it.
- **`version` is not the token.** `version` counts deployments. It is always
  `0` for drafts and undeployed workflows.
- **Large integers:** JavaScript `JSON.parse` rounds integers above 2^53. If a
  task input holds one, a read-then-write round trip changes it quietly.
- **Permissions:** reads and previews need `automation:workflows:read`, writes
  and deploys need `automation:workflows:write`, and draft runs need
  `automation:workflows:run`. Editing someone
  else's workflow may need admin access (`?adminAccess=true` plus
  `automation:workflows:admin`).

## Minimal ad-hoc function sketch

```js
const base = '/platform/automation/v1';
const json = { 'Content-Type': 'application/json' };

export default async function ({ id, token, workflow, deploy }) {
  const q = `?optimistic-locking-version=${encodeURIComponent(token)}`;
  let res = await fetch(`${base}/workflows/${id}/draft${q}`,
                        { method: 'PUT', headers: json, body: JSON.stringify(workflow) });
  if (res.status === 409) return { conflict: (await res.json()).error.details };
  if (!res.ok) return { error: await res.json() };
  token = (await res.json()).optimisticLockingVersion;     // chain it, no re-GET

  if (deploy) {
    res = await fetch(`${base}/workflows/${id}/draft/deploy?optimistic-locking-version=${encodeURIComponent(token)}`,
                      { method: 'POST' });
    if (res.status === 409) return { conflict: (await res.json()).error.details };
    if (!res.ok) return { error: await res.json() };
    token = (await res.json()).optimisticLockingVersion;
  }
  return { id, token };   // the agent keeps both for its next call
}
```

## dtctl equivalents (for orientation)

| Step | dtctl | API |
|---|---|---|
| Read | `dtctl get workflow <id> --draft -o yaml` | `GET /workflows/{id}/draft` |
| Save | `dtctl apply -f wf.yaml --draft --write-id` | `PUT /workflows/{id}/draft` (the id stays in agent state) |
| Validate | `dtctl verify event-trigger`, `exec preview-schedule-trigger`, `exec preview-expression` | `/event-triggers/validate`, `/schedules/preview`, `/expressions/preview` |
| Test | `dtctl exec workflow <id> --draft` | `POST /workflows/{id}/draft/run` |
| Deploy | `dtctl deploy workflow <id>` | `POST /workflows/{id}/draft/deploy` |

dtctl doesn't send the token yet. CORE-274 adds that.
