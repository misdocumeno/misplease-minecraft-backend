import { test } from 'node:test'
import assert from 'node:assert/strict'
import { RegisterUseCase } from './RegisterUseCase'
import { CaseSensitivityUsernamePolicy } from '@/domain/policies/CaseSensitivityUsernamePolicy'
import { AuthService } from '@/domain/services/AuthService'
import { FakePasswordHasher, FakeUuidGenerator, InMemoryPlayerRepository } from '@/test/fakes'

function setup(repo = new InMemoryPlayerRepository()) {
    const authService = new AuthService(repo, new FakePasswordHasher(), new FakeUuidGenerator())
    const useCase = new RegisterUseCase(authService, new CaseSensitivityUsernamePolicy(repo))
    return { repo, useCase }
}

test('registers a valid player and stores the hashed password', async () => {
    const { repo, useCase } = setup()
    const result = await useCase.execute('Steve_1', 'hunter2')
    assert.deepEqual(result, { type: 'Success', uuid: 'uuid:Steve_1' })
    const saved = repo.rows.get('steve_1')
    assert.equal(saved?.username, 'Steve_1')
    assert.equal(saved?.passwordHash, 'hashed:hunter2')
})

test('rejects usernames that are too short, too long, or have illegal characters', async () => {
    const { useCase } = setup()
    for (const username of ['ab', 'a'.repeat(17), 'bad-name', 'bad name', 'abc!', 'abc!!!']) {
        assert.deepEqual(await useCase.execute(username, 'hunter2'), { type: 'InvalidCredentials' }, username)
    }
})

test('rejects a trailing newline in username or password', async () => {
    const { useCase } = setup()
    assert.deepEqual(await useCase.execute('Steve\n', 'hunter2'), { type: 'InvalidCredentials' })
    assert.deepEqual(await useCase.execute('Steve', 'hunter2\n'), { type: 'InvalidCredentials' })
})

test('rejects short or non-printable passwords', async () => {
    const { useCase } = setup()
    for (const password of ['ab', '  abc  ', 'abc def', 'abc\tdef']) {
        assert.deepEqual(await useCase.execute('Steve', password), { type: 'InvalidCredentials' }, JSON.stringify(password))
    }
})

test('rejects an existing username in any capitalization', async () => {
    const repo = new InMemoryPlayerRepository()
    repo.seed('uuid:Steve', 'Steve', 'hashed:old')
    const { useCase } = setup(repo)
    assert.deepEqual(await useCase.execute('Steve', 'hunter2'), { type: 'UsernameAlreadyTaken' })
    assert.deepEqual(await useCase.execute('steve', 'hunter2'), { type: 'UsernameAlreadyTaken' })
})
