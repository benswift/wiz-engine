---
name: task
match:
  - tasks/**/*.md
filename: dated
future_date: a task is dated by when it was made
schema:
  type: object
  properties:
    title: {type: string, minLength: 1}
    status: {enum: [open, blocked, done]}
    due_date: {$ref: common.json#/$defs/date}
    agent: {$ref: common.json#/$defs/link}
    depends_on: {type: array, items: {$ref: common.json#/$defs/link}}
    about: {type: array, items: {$ref: common.json#/$defs/link}}
    tags: {type: array, items: {type: string}}
    unit: {type: string}
  additionalProperties: false
---

Something to do, dated by when it was made.
