---
name: project
folder: projects
match:
- projects/**/*.md
filename: kebab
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
    sponsor:
      $ref: common.json#/$defs/orgs_link
  additionalProperties: false
---

A long-running program of work that deliveries and notes belong to.
