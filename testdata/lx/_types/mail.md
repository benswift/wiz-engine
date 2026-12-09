---
name: mail
folder: _mail
match:
- _mail/**/*.md
filename: any
schema:
  type: object
  properties:
    title:
      type: string
      minLength: 1
    date_sent:
      $ref: common.json#/$defs/date_or_time
      description: the time it was sent, like 2026-10-29T06:37:51+11:00
    sender:
      type: string
    recipient:
      type: array
      items:
        type: string
    cc_recipient:
      type: array
      items:
        type: string
    bcc_recipient:
      type: array
      items:
        type: string
    message_id:
      type: string
    in_reply_to:
      type: string
    references:
      type: array
      items:
        type: string
    message_attachment:
      type: array
      items:
        type: object
        properties:
          name:
            type: string
          encoding_format:
            type: string
          content_size:
            type: integer
        additionalProperties: false
    folder:
      type: array
      items:
        type: string
    summary:
      type: string
      description: the start of the message's own text, without quoted history, on one line
  additionalProperties: false
---

One message from the convenor mailbox, written by `admin/tools/mail-export` on
the server. Automation owns these records: cite a message in a record's `source` by
its `message_id` rather than editing it.
