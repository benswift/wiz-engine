---
name: task
folder: tasks
match:
- tasks/**/*.md
filename: dated
future_date: a task is dated by when it was made; rename it with that date, and put a deadline in `due_date`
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
      - open
      - blocked
      - done
      - cancelled
      description: open, blocked (held up by something outside the vault), done or cancelled (nobody will now do it)
    agent:
      $ref: common.json#/$defs/people_link
    requested_by:
      $ref: common.json#/$defs/people_link
      description: who asked for it, when that isn't the agent
    due_date:
      $ref: common.json#/$defs/date
    delivery:
      $ref: common.json#/$defs/deliveries_link
    about:
      type: array
      items:
        anyOf:
        - $ref: common.json#/$defs/people_link
        - $ref: common.json#/$defs/orgs_link
        - $ref: common.json#/$defs/projects_link
        - $ref: common.json#/$defs/deliveries_link
        - $ref: common.json#/$defs/events_link
      description: 'what it concerns: links to people, orgs, projects, deliveries or events'
    depends_on:
      type: array
      items:
        $ref: common.json#/$defs/tasks_link
      description: tasks that must be done first, each a link written "[[tasks/name]]"
    job:
      type: string
      pattern: ^[a-z0-9]+(-[a-z0-9]+)*$
      description: 'for a task assigned to the server: the job to run, named after its file in admin/jobs'
  additionalProperties: false
---

Something someone has to do, dated by when it was made.
