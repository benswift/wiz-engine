---
name: archive
folder: archive
match:
- archive/**/*.md
filename: kebab
schema:
  type: object
  required: [source]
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
    date_modified:
      $ref: common.json#/$defs/date
    encoding_format:
      type: string
      description: the original's file type, such as docx or pdf
  additionalProperties: false
---

A snapshot imported from SharePoint; new facts go in records, never here.
