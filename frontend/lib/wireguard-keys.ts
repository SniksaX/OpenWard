import { x25519 } from '@noble/curves/ed25519.js'

/** Mirrors the placeholder that backend/src/services/peers.service.go returns. */
const PRIVATE_KEY_PLACEHOLDER = '<PRIVATE_KEY>'

export interface WireGuardKeyPair {
  privateKey: string
  publicKey: string
}

function toBase64(bytes: Uint8Array): string {
  return btoa(String.fromCharCode(...bytes))
}

function fromBase64(encoded: string): Uint8Array {
  return Uint8Array.from(atob(encoded), (char) => char.charCodeAt(0))
}

/** Same result as `wg pubkey`: base64 private key in, base64 public key out. */
export function derivePublicKey(privateKey: string): string {
  return toBase64(x25519.getPublicKey(fromBase64(privateKey)))
}

/**
 * Same result as `wg genkey` and `wg pubkey`. It uses crypto.getRandomValues
 * and not crypto.subtle, which browsers disable on the plain HTTP dashboard.
 */
export function generateKeyPair(): WireGuardKeyPair {
  const bytes = crypto.getRandomValues(new Uint8Array(32))
  bytes[0] &= 248
  bytes[31] = (bytes[31] & 127) | 64
  const privateKey = toBase64(bytes)
  bytes.fill(0)
  return { privateKey, publicKey: derivePublicKey(privateKey) }
}

/** Puts the private key in the config, or throws if the placeholder is not there exactly once. */
export function insertPrivateKey(config: string, privateKey: string): string {
  const parts = config.split(PRIVATE_KEY_PLACEHOLDER)
  if (parts.length !== 2) {
    throw new Error('the gateway returned a config without exactly one private key placeholder')
  }
  return parts.join(privateKey)
}
