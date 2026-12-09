---
name: common
schema:
  $defs:
    date:
      type: string
      format: date
      description: a date in the form YYYY-MM-DD
    people_link:
      type: string
      pattern: ^\[\[people/[^\]|#]+([#|][^\]]*)?\]\]$
      description: a link to a record in people/, written "[[people/name]]"
    orgs_link:
      type: string
      pattern: ^\[\[orgs/[^\]|#]+([#|][^\]]*)?\]\]$
      description: a link to a record in orgs/, written "[[orgs/name]]"
    projects_link:
      type: string
      pattern: ^\[\[projects/[^\]|#]+([#|][^\]]*)?\]\]$
      description: a link to a record in projects/, written "[[projects/name]]"
    deliveries_link:
      type: string
      pattern: ^\[\[deliveries/[^\]|#]+([#|][^\]]*)?\]\]$
      description: a link to a record in deliveries/, written "[[deliveries/name]]"
    tasks_link:
      type: string
      pattern: ^\[\[tasks/[^\]|#]+([#|][^\]]*)?\]\]$
      description: a link to a record in tasks/, written "[[tasks/name]]"
    events_link:
      type: string
      pattern: ^\[\[events/[^\]|#]+([#|][^\]]*)?\]\]$
      description: a link to a record in events/, written "[[events/name]]"
    date_or_time:
      type: string
      pattern: '^\d{4}-\d{2}-\d{2}(T\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}:\d{2}))?$'
      description: a date (YYYY-MM-DD), or a time with its offset, like 2026-10-29T09:00:00+11:00
    source:
      anyOf:
      - type: string
      - type: array
        items:
          type: string
      description: 'where an imported or filed record came from: text, or a list of them'
---

Definitions shared by the other types, referenced as `common.json#/$defs/<name>`.
