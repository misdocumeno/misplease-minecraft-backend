import { test } from 'node:test'
import assert from 'node:assert/strict'
import { EventEmitter } from 'node:events'
import { logEvent, newRequestId, requestLogger } from './logger'

function captureConsole(fn: () => void): string[] {
    const lines: string[] = []
    const originalLog = console.log
    const originalWarn = console.warn
    const originalError = console.error
    console.log = (line: string) => lines.push(line)
    console.warn = (line: string) => lines.push(line)
    console.error = (line: string) => lines.push(line)
    try {
        fn()
    } finally {
        console.log = originalLog
        console.warn = originalWarn
        console.error = originalError
    }
    return lines
}

test('logEvent emits one JSON object with _msg and explicit fields', () => {
    const lines = captureConsole(() => logEvent('info', 'session.create', { username: 'Steve', loginId: 'id-1' }))
    assert.equal(lines.length, 1)
    const parsed = JSON.parse(lines[0]!)
    assert.equal(parsed.svc, 'auth')
    assert.equal(parsed.level, 'info')
    assert.equal(parsed.event, 'session.create')
    assert.equal(parsed._msg, 'session.create')
    assert.equal(parsed.username, 'Steve')
    assert.equal(parsed.loginId, 'id-1')
    assert.ok(typeof parsed.ts === 'string' && !Number.isNaN(Date.parse(parsed.ts)))
})

test('requestLogger echoes a client request id and logs the request once it finishes', () => {
    const lines = captureConsole(() => {
        const req = {
            method: 'POST',
            path: '/session/login',
            body: { username: 'Steve', password: 'super-secret-password' },
            header: (name: string) => (name.toLowerCase() === 'x-request-id' ? 'client-id-123' : undefined),
            ip: '10.0.0.5',
        }
        const res = Object.assign(new EventEmitter(), {
            statusCode: 200,
            locals: {} as Record<string, unknown>,
            headers: {} as Record<string, string>,
            setHeader(name: string, value: string) {
                this.headers[name] = value
            },
        })
        requestLogger(req as never, res as never, () => {})
        res.emit('finish')
    })
    const parsed = JSON.parse(lines[0]!)
    assert.equal(parsed.event, 'http.request')
    assert.equal(parsed.requestId, 'client-id-123')
    assert.equal(parsed.username, 'Steve')
    assert.equal(parsed.method, 'POST')
    assert.equal(parsed.path, '/session/login')
    assert.equal(parsed.status, 200)
    assert.ok(typeof parsed.ms === 'number')
    // Credentials must never appear in auth logs.
    assert.ok(!lines[0]!.includes('super-secret-password'))
    assert.ok(!lines[0]!.includes('password'))
})

test('requestLogger replaces absent or overlong request ids with a fresh UUID', () => {
    for (const headerId of [undefined, 'x'.repeat(129)]) {
        const lines = captureConsole(() => {
            const req = {
                method: 'GET',
                path: '/session/authenticated',
                header: (name: string) => (name.toLowerCase() === 'x-request-id' ? headerId : undefined),
                ip: '127.0.0.1',
            }
            const res = Object.assign(new EventEmitter(), {
                statusCode: 200,
                locals: {} as Record<string, unknown>,
                headers: {} as Record<string, string>,
                setHeader(name: string, value: string) {
                    this.headers[name] = value
                },
            })
            requestLogger(req as never, res as never, () => {})
            const id = res.headers['X-Request-Id']
            assert.match(id!, /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/)
            res.emit('finish')
        })
        const parsed = JSON.parse(lines[0]!)
        assert.equal(parsed.requestId.length, 36)
    }
})

test('requestLogger logs 5xx responses at error level', () => {
    const lines = captureConsole(() => {
        const req = {
            method: 'POST',
            path: '/auth/login',
            body: {},
            header: () => undefined,
            ip: '127.0.0.1',
        }
        const res = Object.assign(new EventEmitter(), {
            statusCode: 500,
            locals: {} as Record<string, unknown>,
            headers: {} as Record<string, string>,
            setHeader(name: string, value: string) {
                this.headers[name] = value
            },
        })
        requestLogger(req as never, res as never, () => {})
        res.emit('finish')
    })
    assert.equal(JSON.parse(lines[0]!).level, 'error')
})

test('newRequestId returns distinct UUIDs', () => {
    const a = newRequestId()
    const b = newRequestId()
    assert.notEqual(a, b)
    assert.match(a, /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
})
