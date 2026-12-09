---
name: note
folder: notes
match:
  - "*.md"
  - notes/**/*.md
priority: -1
exclude:
  - AGENTS.md
filename: dated
schema:
  type: object
  properties:
    title: {type: string, minLength: 1}
    tags: {type: array, items: {type: string}}
    about: {type: array, items: {$ref: common.json#/$defs/link}}
    source: {type: string}
    url: {type: string, format: uri}
  additionalProperties: false
---

Anything worth keeping that no other type claims.
