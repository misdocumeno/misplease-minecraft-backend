import { test } from 'node:test'
import assert from 'node:assert/strict'
import { requireAdminToken } from './adminAuth'

function run(configured: string | undefined, authorization: string | undefined) {
    const previous = process.env.AUTH_ADMIN_TOKEN
    if (configured === undefined) delete process.env.AUTH_ADMIN_TOKEN
    else process.env.AUTH_ADMIN_TOKEN = configured

    let status = 0
    let body: unknown
    let nextCalled = false
    const req = { header: (name: string) => (name === 'authorization' ? authorization : undefined) }
    const res = {
        status(code: number) {
            status = code
            return this
        },
        json(payload: unknown) {
            body = payload
            return this
        },
    }
    try {
        requireAdminToken(req as never, res as never, () => {
            nextCalled = true
        })
    } finally {
        if (previous === undefined) delete process.env.AUTH_ADMIN_TOKEN
        else process.env.AUTH_ADMIN_TOKEN = previous
    }
    return { status, body, nextCalled }
}

const TOKEN = '0123456789abcdef0123456789abcdef'

test('admin API is disabled when no or too-short token is configured', () => {
    for (const configured of [undefined, '', 'short']) {
        const result = run(configured, `Bearer ${TOKEN}`)
        assert.equal(result.status, 503)
        assert.deepEqual(result.body, { ok: false, code: 'AdminDisabled' })
        assert.equal(result.nextCalled, false)
    }
})

test('rejects missing, malformed or wrong bearer tokens', () => {
    for (const authorization of [undefined, '', TOKEN, 'Basic abc', `Bearer ${TOKEN}x`]) {
        const result = run(TOKEN, authorization)
        assert.equal(result.status, 401, String(authorization))
        assert.deepEqual(result.body, { ok: false, code: 'Unauthorized' })
        assert.equal(result.nextCalled, false)
    }
})

test('accepts the configured token with a case-insensitive Bearer scheme', () => {
    assert.equal(run(TOKEN, `Bearer ${TOKEN}`).nextCalled, true)
    assert.equal(run(TOKEN, `bearer ${TOKEN}`).nextCalled, true)
})
