---
name: person
folder: people
match:
- people/**/*.md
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
    given_name:
      type: string
    family_name:
      type: string
    email:
      type: string
      format: email
    telephone:
      type: string
    job_title:
      type: string
    works_for:
      type: array
      items:
        $ref: common.json#/$defs/orgs_link
  additionalProperties: false
---

A person: a colleague, client, presenter or contact.
