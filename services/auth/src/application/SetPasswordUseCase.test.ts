import { test } from 'node:test'
import assert from 'node:assert/strict'
import { SetPasswordUseCase } from './SetPasswordUseCase'
import { CaseSensitivityUsernamePolicy } from '@/domain/policies/CaseSensitivityUsernamePolicy'
import { AuthService } from '@/domain/services/AuthService'
import { FakePasswordHasher, FakeUuidGenerator, InMemoryPlayerRepository } from '@/test/fakes'

function setup() {
    const repo = new InMemoryPlayerRepository()
    repo.seed('uuid:Steve', 'Steve', 'hashed:old')
    const hasher = new FakePasswordHasher()
    const authService = new AuthService(repo, hasher, new FakeUuidGenerator())
    const useCase = new SetPasswordUseCase(authService, new CaseSensitivityUsernamePolicy(repo))
    return { repo, hasher, useCase }
}

test('rejects invalid username or password shapes', async () => {
    const { useCase } = setup()
    assert.deepEqual(await useCase.execute('ab', 'newpass'), { type: 'InvalidCredentials' })
    assert.deepEqual(await useCase.execute('Steve!', 'newpass'), { type: 'InvalidCredentials' })
    assert.deepEqual(await useCase.execute('Steve', 'ab'), { type: 'InvalidCredentials' })
    assert.deepEqual(await useCase.execute('Steve', ' new pass '), { type: 'InvalidCredentials' })
})

test('returns NotFound for an unknown username', async () => {
    const { useCase } = setup()
    assert.deepEqual(await useCase.execute('Nobody', 'newpass'), { type: 'NotFound' })
})

test('updates the hash using the canonical casing on WrongCase', async () => {
    const { repo, hasher, useCase } = setup()
    assert.deepEqual(await useCase.execute('steve', 'newpass'), { type: 'Success' })
    assert.equal(repo.rows.get('steve')?.username, 'Steve')
    assert.equal(repo.rows.get('steve')?.passwordHash, 'hashed:newpass')
    assert.equal(await hasher.compare(repo.rows.get('steve')!.passwordHash, 'newpass'), true)
    assert.equal(await hasher.compare(repo.rows.get('steve')!.passwordHash, 'old'), false)
})
