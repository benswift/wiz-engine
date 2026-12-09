---
name: common
schema:
  $defs:
    date:
      type: string
      format: date
      description: a date in the form YYYY-MM-DD
    link:
      type: string
      pattern: ^\[\[[^\]]+\]\]$
      description: a link, written "[[folder/name]]"
---

Definitions the other types share.
