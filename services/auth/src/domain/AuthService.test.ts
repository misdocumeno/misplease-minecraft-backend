import { test } from 'node:test'
import assert from 'node:assert/strict'
import { AuthService } from './services/AuthService'
import { CaseSensitivityUsernamePolicy } from './policies/CaseSensitivityUsernamePolicy'
import { FakePasswordHasher, FakeUuidGenerator, InMemoryPlayerRepository } from '@/test/fakes'

function setup() {
    const repo = new InMemoryPlayerRepository()
    const hasher = new FakePasswordHasher()
    const service = new AuthService(repo, hasher, new FakeUuidGenerator())
    return { repo, service }
}

test('validateCredentials returns the uuid only for a matching hash', async () => {
    const { repo, service } = setup()
    repo.seed('uuid:Steve', 'Steve', 'hashed:hunter2')
    assert.equal(await service.validateCredentials('Steve', 'hunter2'), 'uuid:Steve')
    assert.equal(await service.validateCredentials('Steve', 'wrong'), null)
    assert.equal(await service.validateCredentials('Nobody', 'hunter2'), null)
})

test('register derives the uuid and stores a hash, never the plaintext password', async () => {
    const { repo, service } = setup()
    const uuid = await service.register('Alex', 'hunter2')
    assert.equal(uuid, 'uuid:Alex')
    const row = repo.rows.get('alex')
    assert.equal(row?.passwordHash, 'hashed:hunter2')
    assert.ok(!row?.passwordHash.includes('Alex'))
})

test('setPassword returns whether a row was updated', async () => {
    const { repo, service } = setup()
    repo.seed('uuid:Steve', 'Steve', 'hashed:old')
    assert.equal(await service.setPassword('Steve', 'newpass'), true)
    assert.equal(repo.rows.get('steve')?.passwordHash, 'hashed:newpass')
    assert.equal(await service.setPassword('Nobody', 'newpass'), false)
})

test('unregister returns whether a row was deleted', async () => {
    const { repo, service } = setup()
    repo.seed('uuid:Steve', 'Steve', 'hashed:old')
    assert.equal(await service.unregister('Steve'), true)
    assert.equal(repo.rows.size, 0)
    assert.equal(await service.unregister('Steve'), false)
})

test('case policy distinguishes exact match, wrong case and not found', async () => {
    const { repo } = setup()
    repo.seed('uuid:Steve', 'Steve', 'hashed:old')
    const policy = new CaseSensitivityUsernamePolicy(repo)
    assert.deepEqual(await policy.check('Steve'), { type: 'ExactMatch', username: 'Steve', uuid: 'uuid:Steve' })
    assert.deepEqual(await policy.check('sTeVe'), { type: 'WrongCase', correctUsername: 'Steve', uuid: 'uuid:Steve' })
    assert.deepEqual(await policy.check('Nobody'), { type: 'NotFound' })
})
