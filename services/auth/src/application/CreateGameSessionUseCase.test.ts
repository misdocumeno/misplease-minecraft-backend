import { test } from 'node:test'
import assert from 'node:assert/strict'
import { CreateGameSessionUseCase } from './CreateGameSessionUseCase'
import { AuthService } from '@/domain/services/AuthService'
import { FakePasswordHasher, FakeUuidGenerator, InMemoryPlayerRepository, SpySessionStore } from '@/test/fakes'

function setup() {
    const repo = new InMemoryPlayerRepository()
    repo.seed('uuid:Steve', 'Steve', 'hashed:hunter2')
    const authService = new AuthService(repo, new FakePasswordHasher(), new FakeUuidGenerator())
    const sessions = new SpySessionStore()
    return { useCase: new CreateGameSessionUseCase(authService, sessions), sessions }
}

test('creates a session only after the credentials validate', async () => {
    const { useCase, sessions } = setup()
    const originalLog = console.log
    console.log = () => {}
    try {
        assert.equal(await useCase.execute('Steve', 'hunter2', 'login-1'), 'uuid:Steve')
        assert.deepEqual(sessions.created, [{ username: 'Steve', loginId: 'login-1' }])
    } finally {
        console.log = originalLog
    }
})

test('does not create a session on invalid credentials', async () => {
    const { useCase, sessions } = setup()
    const originalLog = console.log
    console.log = () => {}
    try {
        assert.equal(await useCase.execute('Steve', 'wrong', 'login-2'), null)
        assert.equal(sessions.created.length, 0)
        assert.equal(sessions.sessions.size, 0)
    } finally {
        console.log = originalLog
    }
})
