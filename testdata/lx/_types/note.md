---
name: note
folder: notes
match:
- notes/**/*.md
filename: dated
schema:
  type: object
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
  additionalProperties: false
---

Anything worth keeping that no other type claims: a call, an idea, a meeting, dated by its event.
