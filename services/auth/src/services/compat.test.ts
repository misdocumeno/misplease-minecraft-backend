import { test } from 'node:test'
import assert from 'node:assert/strict'
import { LegacyAuthMePasswordHasher } from './LegacyAuthMePasswordHasher'
import { BukkitOfflineUUIDGenerator } from './BukkitOfflineUUIDGenerator'

test('verifies a fixed AuthMe-format hash (existing accounts keep working)', async () => {
    const hasher = new LegacyAuthMePasswordHasher()
    const stored = '$SHA$00112233445566778899aabbccddeeff$84275e2be5666918c3bd76e098e6f1c12dbf1139266dd286477f72312d15bd38'
    assert.equal(await hasher.compare(stored, 'hunter2'), true)
    assert.equal(await hasher.compare(stored, 'hunter3'), false)
})

test('hash() produces a $SHA$<salt>$<hash> that compare() accepts', async () => {
    const hasher = new LegacyAuthMePasswordHasher()
    const hash = await hasher.hash('s3cret!')
    const parts = hash.split('$')
    assert.equal(parts.length, 4)
    assert.equal(parts[1], 'SHA')
    assert.equal(parts[2]?.length, 32)
    assert.match(parts[2]!, /^[0-9a-f]{32}$/)
    assert.match(parts[3]!, /^[0-9a-f]{64}$/)
    assert.equal(await hasher.compare(hash, 's3cret!'), true)
    assert.equal(await hasher.compare(hash, 'other'), false)
})

test('two hashes of the same password use different salts', async () => {
    const hasher = new LegacyAuthMePasswordHasher()
    const a = await hasher.hash('same')
    const b = await hasher.hash('same')
    assert.notEqual(a, b)
    assert.equal(await hasher.compare(a, 'same'), true)
    assert.equal(await hasher.compare(b, 'same'), true)
})

test('rejects malformed stored hashes instead of throwing', async () => {
    const hasher = new LegacyAuthMePasswordHasher()
    for (const bad of ['', 'not-a-hash', '$SHA$onlysalt', '$BCRYPT$abc$def']) {
        assert.equal(await hasher.compare(bad, 'hunter2'), false, bad)
    }
})

test('offline UUIDs match Bukkit/Java UUID.nameUUIDFromBytes for OfflinePlayer:<name>', async () => {
    const generator = new BukkitOfflineUUIDGenerator()
    assert.equal(await generator.fromUsername('Notch'), 'b50ad385-829d-3141-a216-7e7d7539ba7f')
    assert.equal(await generator.fromUsername('Steve'), '5627dd98-e6be-3c21-b8a8-e92344183641')
    assert.equal(await generator.fromUsername('misdocumeno'), 'f62a41ae-4198-391b-ad68-6dbbc530da23')
})
