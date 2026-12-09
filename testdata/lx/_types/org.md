---
name: org
folder: orgs
match:
- orgs/**/*.md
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
    url:
      type: string
      format: uri
    email:
      type: string
      format: email
    telephone:
      type: string
    parent_organization:
      $ref: common.json#/$defs/orgs_link
  additionalProperties: false
---

An organisation: a client, partner, funder or part of one.
