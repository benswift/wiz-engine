---
name: event
folder: events
match:
- events/**/*.md
filename: dated
schema:
  type: object
  required: [start_date]
  properties:
    title:
      type: string
      minLength: 1
    start_date:
      $ref: common.json#/$defs/date_or_time
      description: a date (YYYY-MM-DD) for an all-day event, or a time like 2026-10-29T09:00:00+11:00
    end_date:
      $ref: common.json#/$defs/date_or_time
      description: a date (YYYY-MM-DD, the last day) for an all-day event, or a time like 2026-10-29T10:00:00+11:00
    all_day:
      type: boolean
    location:
      type: string
    organizer:
      type: string
      description: a link to a person, written "[[people/name]]", or a name and email
    attendee:
      type: array
      items:
        type: string
      description: a list, each item a link to a person, written "[[people/name]]", or a name and email
    description:
      type: string
    busy:
      enum:
      - free
      - tentative
      - busy
      - out of office
      - working elsewhere
    calendar:
      type: string
    uid:
      type: string
    source:
      $ref: common.json#/$defs/source
  additionalProperties: false
---

One occurrence of a calendar event, written by `calendar-archive` from a
calendar's published feed and its invites. The exporter owns the record and
rewrites it every run, so a note about a meeting, or a delivery with a calendar
hold, links to it in `about` rather than editing it.
