import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import test from 'node:test'
import { derivePublicKey, generateKeyPair, insertPrivateKey } from './wireguard-keys.ts'

const hexToBase64 = (hex) => Buffer.from(hex, 'hex').toString('base64')

test('derives the RFC 7748 public key', () => {
  assert.equal(
    derivePublicKey(hexToBase64('77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a')),
    hexToBase64('8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a'),
  )
})

test('generates clamped, distinct 44 character keys', () => {
  for (let i = 0; i < 64; i++) {
    const { privateKey, publicKey } = generateKeyPair()
    assert.equal(privateKey.length, 44)
    assert.equal(publicKey.length, 44)
    const bytes = Buffer.from(privateKey, 'base64')
    assert.equal(bytes.length, 32)
    assert.equal(bytes[0] & 7, 0)
    assert.equal(bytes[31] & 192, 64)
  }
  const first = generateKeyPair()
  const second = generateKeyPair()
  assert.notEqual(first.privateKey, second.privateKey)
  assert.notEqual(first.publicKey, second.publicKey)
})

test('works without crypto.subtle, as on plain HTTP', () => {
  const original = Object.getOwnPropertyDescriptor(globalThis, 'crypto')
  const getRandomValues = (array) => original.get.call(globalThis).getRandomValues(array)
  Object.defineProperty(globalThis, 'crypto', { configurable: true, value: { getRandomValues } })
  try {
    assert.equal(generateKeyPair().publicKey.length, 44)
  } finally {
    Object.defineProperty(globalThis, 'crypto', original)
  }
})

test('replaces exactly one placeholder', () => {
  assert.equal(insertPrivateKey('PrivateKey = <PRIVATE_KEY>\nDNS = x', 'KEY='), 'PrivateKey = KEY=\nDNS = x')
  assert.throws(() => insertPrivateKey('PrivateKey = abc', 'KEY='), /placeholder/)
  assert.throws(() => insertPrivateKey('<PRIVATE_KEY> <PRIVATE_KEY>', 'KEY='), /placeholder/)
})

const hasWg = spawnSync('wg', ['--version']).status === 0

test('matches wg pubkey', { skip: hasWg ? false : 'wg is not installed' }, () => {
  for (let i = 0; i < 8; i++) {
    const { privateKey, publicKey } = generateKeyPair()
    assert.equal(execFileSync('wg', ['pubkey'], { input: privateKey + '\n' }).toString().trim(), publicKey)
  }
})
