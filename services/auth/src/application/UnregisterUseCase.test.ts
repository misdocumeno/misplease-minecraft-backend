import { test } from 'node:test'
import assert from 'node:assert/strict'
import { UnregisterUseCase } from './UnregisterUseCase'
import { CaseSensitivityUsernamePolicy } from '@/domain/policies/CaseSensitivityUsernamePolicy'
import { AuthService } from '@/domain/services/AuthService'
import { FakePasswordHasher, FakeUuidGenerator, InMemoryPlayerRepository } from '@/test/fakes'

function setup() {
    const repo = new InMemoryPlayerRepository()
    repo.seed('uuid:Steve', 'Steve', 'hashed:old')
    const authService = new AuthService(repo, new FakePasswordHasher(), new FakeUuidGenerator())
    const useCase = new UnregisterUseCase(authService, new CaseSensitivityUsernamePolicy(repo))
    return { repo, useCase }
}

test('rejects invalid usernames', async () => {
    const { useCase } = setup()
    for (const username of ['ab', 'Steve!', 'steve\n']) {
        assert.deepEqual(await useCase.execute(username), { type: 'InvalidCredentials' }, JSON.stringify(username))
    }
})

test('returns NotFound for an unknown username', async () => {
    const { useCase } = setup()
    assert.deepEqual(await useCase.execute('Nobody'), { type: 'NotFound' })
})

test('deletes the row and returns the canonical username on WrongCase', async () => {
    const { repo, useCase } = setup()
    assert.deepEqual(await useCase.execute('steve'), { type: 'Success', username: 'Steve' })
    assert.equal(repo.rows.size, 0)
})
