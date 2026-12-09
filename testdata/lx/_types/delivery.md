---
name: delivery
folder: deliveries
match:
- deliveries/**/*.md
filename: dated
future_date: a delivery is dated by its first enquiry; rename it with that date, and put the event's date in `start_date`
schema:
  type: object
  required: [status]
  properties:
    title:
      type: string
      minLength: 1
    source:
      $ref: common.json#/$defs/source
    tags:
      type: array
      items:
        type: string
    aliases:
      type: array
      items:
        type: string
    status:
      enum:
      - enquiry
      - confirmed
      - delivered
      - cancelled
    start_date:
      $ref: common.json#/$defs/date
    end_date:
      $ref: common.json#/$defs/date
    location:
      type: string
    organizer:
      $ref: common.json#/$defs/orgs_link
    project:
      $ref: common.json#/$defs/projects_link
    performer:
      type: array
      items:
        $ref: common.json#/$defs/people_link
    expected_attendance:
      type: integer
      minimum: 0
    attendance:
      type: integer
      minimum: 0
    revenue:
      type: number
      minimum: 0
      description: a number of dollars, with 0 meaning pro bono
    cost:
      type: number
      minimum: 0
      description: dollars spent delivering it, such as travel, accommodation, materials and paid external presenters, but not the team's own time
    about:
      type: array
      items:
        $ref: common.json#/$defs/events_link
      description: the calendar events it holds, each a link written "[[events/name]]"
  additionalProperties: false
---

One occasion of LX work for a client, from first enquiry to delivered, dated by the enquiry.
