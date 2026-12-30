import { test } from 'node:test'
import assert from 'node:assert/strict'
import { LoginUseCase } from './LoginUseCase'
import { CaseSensitivityUsernamePolicy } from '@/domain/policies/CaseSensitivityUsernamePolicy'
import { AuthService } from '@/domain/services/AuthService'
import { FakePasswordHasher, FakeUuidGenerator, InMemoryPlayerRepository } from '@/test/fakes'

function setup() {
    const repo = new InMemoryPlayerRepository()
    repo.seed('uuid:Steve', 'Steve', 'hashed:hunter2')
    const authService = new AuthService(repo, new FakePasswordHasher(), new FakeUuidGenerator())
    const useCase = new LoginUseCase(authService, new CaseSensitivityUsernamePolicy(repo))
    return useCase
}

test('logs in with exact username and correct password', async () => {
    assert.deepEqual(await setup().execute('Steve', 'hunter2'), { type: 'Success', uuid: 'uuid:Steve' })
})

test('rejects a wrong password', async () => {
    assert.deepEqual(await setup().execute('Steve', 'wrong'), { type: 'InvalidCredentials' })
})

test('reports WrongCase when the password is correct but casing differs', async () => {
    assert.deepEqual(await setup().execute('steve', 'hunter2'), {
        type: 'WrongCase',
        correctUsername: 'Steve',
        uuid: 'uuid:Steve',
    })
})

test('does not leak the correct casing when the password is wrong', async () => {
    assert.deepEqual(await setup().execute('steve', 'wrong'), { type: 'InvalidCredentials' })
})

test('rejects an unknown user', async () => {
    assert.deepEqual(await setup().execute('Nobody', 'hunter2'), { type: 'InvalidCredentials' })
})
