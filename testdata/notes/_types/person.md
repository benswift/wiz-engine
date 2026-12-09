---
name: person
match:
  - people/**/*.md
schema:
  type: object
  properties:
    title: {type: string, minLength: 1}
    email: {type: string, format: email}
  additionalProperties: false
---

A person.
