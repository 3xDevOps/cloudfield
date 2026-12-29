'use strict'

const assert = require('node:assert/strict')
const { test } = require('node:test')

const { deepLinkSuffix, findDeepLink } = require('./deep-link')

const edge = encodeURIComponent('https://edge.example.com')
const server = 'abcdefghijklmnopqrstuvwxyz'
const secret = '#abcdefghijk23456'

test('cloudfield://run opens that run', () => {
  assert.equal(deepLinkSuffix('cloudfield://run/run-7k2m9q4xbd'), '&run=run-7k2m9q4xbd')
})

test('cloudfield://join and claim reach the dashboard as cloudfield:// links', () => {
  const join = `cloudfield://join?edge=${edge}&server=${server}&invitation=inv-7k2m9q4xbd${secret}`
  assert.equal(deepLinkSuffix(join), '#join=' + encodeURIComponent(join))
  const claim = `cloudfield://claim?edge=${edge}&server=${server}${secret}`
  assert.equal(deepLinkSuffix(claim), '#claim=' + encodeURIComponent(claim))
})

test('cloudfield:// links that fail a check are refused', () => {
  for (const link of [
    'cloudfield://run/RUN',
    'cloudfield://other/run-7k2m9q4xbd',
    `cloudfield://claim?edge=${encodeURIComponent('http://edge.example.com')}&server=${server}${secret}`,
    `cloudfield://claim?edge=${edge}&server=${server}`,
    `cloudfield://claim?edge=${edge}&server=${server}&extra=1${secret}`,
    `cloudfield://join?edge=${edge}&server=${server}&invitation=inv-bad${secret}`,
  ]) {
    assert.equal(deepLinkSuffix(link), '', link)
  }
})

test('a cloudfield:// link is found among argv', () => {
  const link = 'cloudfield://run/run-7k2m9q4xbd'
  assert.equal(findDeepLink(['/opt/app/cloudfield-desktop', '--no-sandbox', link]), link)
})

test('other schemes are refused', () => {
  assert.equal(deepLinkSuffix('https://run/run-7k2m9q4xbd'), '')
  assert.equal(deepLinkSuffix('cloudfieldx://run/run-7k2m9q4xbd'), '')
  assert.equal(findDeepLink(['/opt/app/cloudfield-desktop', 'https://example.com', 'cloudfieldx://run/run-7k2m9q4xbd']), '')
})
