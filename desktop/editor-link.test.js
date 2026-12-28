'use strict'

const assert = require('node:assert/strict')
const { test } = require('node:test')

const { EDITOR_LINK } = require('./editor-link')

const prefixes = ['vscode://vscode-remote/ssh-remote+', 'cursor://vscode-remote/ssh-remote+', 'zed://ssh/']

for (const suffix of ['cloudfield', 'cloudfield']) {
  for (const prefix of prefixes) {
    test(`${prefix}run-7k2m9q4xbd.${suffix}/workspace is allowed`, () => {
      assert.ok(EDITOR_LINK.test(`${prefix}run-7k2m9q4xbd.${suffix}/workspace`))
    })
  }
}

for (const refused of [
  'vscode://vscode-remote/ssh-remote+run-7k2m9q4xbd.cloudfield/workspace/extra',
  'vscode://vscode-remote/ssh-remote+run-7k2m9q4xbd.example/workspace',
  'vscode://vscode-remote/ssh-remote+run-7k2m9q4xbd.cloudfield.evil/workspace',
  'vscode://vscode-remote/ssh-remote+-run.cloudfield/workspace',
  'vscode://vscode-remote/ssh-remote+run@x.cloudfield/workspace',
]) {
  test(`${refused} is refused`, () => {
    assert.ok(!EDITOR_LINK.test(refused))
  })
}
