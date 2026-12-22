# Message actions for local plugins

A local plugin can add a button to the action bar of a message in Chat with Calico.
Calico draws the button and the details panel. The plugin supplies JSON over its
existing loopback web endpoint. This works with the sidebar disabled.

## Declare an action

Add this field to `plugin.json` and run `calico plugin validate --strict ./review`
from the parent of your plugin directory.

```json
{
  "message_actions": [
    {
      "id": "checks",
      "title": "Review checks",
      "icon": "git",
      "scope": "topic",
      "path": "/checks",
      "summary": true
    }
  ]
}
```

The Hub includes actions in `GET /api/super/plugins` only when the plugin is
enabled, connected and has a valid proxied `web_url`. The UI follows plugin
list order and then declaration order. Each plugin can declare up to four actions.

| Field | Meaning |
| --- | --- |
| `id` | Required and unique within the plugin. Use `^[a-z][a-z0-9_-]{0,31}$`. |
| `title` | Required accessible label and default panel title. Use a single line of up to 48 characters. |
| `title_zh` | Optional Chinese label with the same constraints. Falls back to `title`. |
| `icon` | Optional. Choose `plug` (default), `chat`, `cpu`, `git`, `terminal`, `gauge`, `chart` or `activity`. |
| `scope` | Required. Choose `message` for one entry or `topic` for a shared result keyed by the topic root. |
| `path` | Required path inside the plugin proxy, up to 2,048 bytes. Each segment starts with a slash and contains only ASCII letters, digits, underscores or hyphens. |
| `summary` | Optional boolean for topic actions. Enables periodic badge requests. Defaults to false. |

The plugin's top-level `icon`, `sidebar.icon` and message actions share the same
monochrome icons. Use `gauge` for a current reading, `chart` for comparisons or
`activity` for a live signal.

The JSON output of `status_cmd` may replace the full array with the same schema.
Omitting the field keeps the manifest value. An empty array, `null` or an invalid
override hides all actions for that probe. The Hub ignores unknown action fields
at runtime. `calico plugin validate` warns about unknown fields in the manifest
and fails with `--strict`. Adding or changing an action declaration in a manifest
requires confirmation during a plugin update.

## Serve details on activation

Click, tap, or keyboard-activate a message action button to open its details panel.
Activate the button again to close it.

Implement a side-effect-free GET handler at the declared path. The browser uses
the authenticated, same-origin plugin proxy. The example above sends this request.

```http
GET /plugins/review/checks?view=detail&lang=en&topic_id=e1 HTTP/1.1
X-Calico-Message-Action: checks
```

The plugin receives the request at `/checks`. For a reply `e2` in a topic rooted
at `e1`, a topic action sends `topic_id=e1` and a message action sends
`message_id=e2`. Chat uses the entry's own ID as the root for a standalone
message or an entry with no known topic. Localize display strings using `lang`
(`en` or `zh`). Return `application/json` with string display fields.

```json
{
  "title": "Review checks",
  "metrics": [
    {"label": "Checks passed", "value": "12 of 12", "exact": "12 passed, 0 failed"}
  ],
  "groups": [
    {
      "title": "Content",
      "subtitle": "Field guide",
      "collapsed": true,
      "rows": [
        {"label": "Reading time", "value": "3 min", "exact": "2 minutes, 54 seconds"}
      ]
    }
  ],
  "note": "Checked the latest revision of the field guide."
}
```

Include at least one metric, group or note. The panel shows up to eight metrics,
64 groups and 64 rows per group. Each group needs a title. Set `collapsed` to
`true` for an expandable group. Optional `exact` text appears on hover.
The client shares the latest in-flight detail for each action and reuses a
successful result for three seconds. You can retry a failed request immediately.
The panel follows the button while it scrolls. Leaving Chat, scrolling the
button out of view, pressing Escape or clicking outside closes the panel.

## Optional topic badges

When `summary` is true, Calico batches visible topics into one GET per action
with `view=summary&lang=en&topic_id=e1&topic_id=e8`. A request covers up to 64
distinct topics. Use short values and omit topics without a badge.

```json
{"badges":{"e1":{"value":"12 of 12","exact":"All 12 checks passed"}}}
```

The client coalesces visibility changes for 150 ms and normally refreshes
every ten seconds while the chat is visible. Unchanged results and failed
requests slow polling to about once every 30 seconds. A failure clears stale
badges. Compact layouts can hide the value beside the icon.

## Privacy and limits

Action requests include only the requested message or topic IDs, the action ID,
language and view as action data. They omit message text, topic membership,
worker links, session metadata and file paths.

Treat request data as untrusted input. Check origin and access in the service
and keep the listener private. Local plugins run with the user's permissions.
The action renderer accepts plain text only and never runs plugin scripts or
loads plugin markup. It rejects redirects, limits responses to 256 KiB and
cancels requests after ten seconds. Failures stay local to the action.
