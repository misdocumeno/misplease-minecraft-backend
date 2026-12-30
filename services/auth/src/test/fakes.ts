import { Player } from '@/domain/entities/Player'
import type { PlayerRecord, PlayerRepository } from '@/domain/repositories/PlayerRepository'
import type { PasswordHasher } from '@/domain/services/PasswordHasher'
import type { UUIDGenerator } from '@/domain/services/UUIDGenerator'
import type { SessionStore } from '@/domain/ports/SessionStore'

/** In-memory PlayerRepository used by unit tests (no Postgres). */
export class InMemoryPlayerRepository implements PlayerRepository {
    readonly rows = new Map<string, PlayerRecord>()

    seed(uuid: string, username: string, passwordHash: string): void {
        this.rows.set(username.toLowerCase(), {
            uuid,
            username,
            passwordHash,
            createdAt: new Date('2026-01-01T00:00:00.000Z'),
        })
    }

    private toPlayer(record: PlayerRecord): Player {
        return new Player(record.uuid, record.username, record.passwordHash)
    }

    async findByUsername(username: string): Promise<Player | null> {
        const record = this.rows.get(username.toLowerCase())
        return record && record.username === username ? this.toPlayer(record) : null
    }

    async findByUsernameCaseInsensitive(username: string): Promise<Player | null> {
        const record = this.rows.get(username.toLowerCase())
        return record ? this.toPlayer(record) : null
    }

    async findByUuid(uuid: string): Promise<Player | null> {
        const record = [...this.rows.values()].find((row) => row.uuid === uuid)
        return record ? this.toPlayer(record) : null
    }

    async findRecordByUsernameCaseInsensitive(username: string): Promise<PlayerRecord | null> {
        return this.rows.get(username.toLowerCase()) ?? null
    }

    async save(player: Player): Promise<void> {
        this.rows.set(player.username.toLowerCase(), {
            uuid: player.uuid,
            username: player.username,
            passwordHash: player.passwordHash,
            createdAt: new Date(),
        })
    }

    async updatePasswordHash(username: string, passwordHash: string): Promise<boolean> {
        const record = this.rows.get(username.toLowerCase())
        if (!record) return false
        record.passwordHash = passwordHash
        return true
    }

    async deleteByUsername(username: string): Promise<boolean> {
        return this.rows.delete(username.toLowerCase())
    }
}

/** Deterministic hasher: the hash is a tagged plaintext, so tests can assert what was stored. */
export class FakePasswordHasher implements PasswordHasher {
    async hash(password: string): Promise<string> {
        return `hashed:${password}`
    }

    async compare(hash: string, password: string): Promise<boolean> {
        return hash === `hashed:${password}`
    }
}

export class FakeUuidGenerator implements UUIDGenerator {
    async fromUsername(username: string): Promise<string> {
        return `uuid:${username}`
    }
}

export class SpySessionStore implements SessionStore {
    readonly sessions = new Map<string, string>()
    readonly created: Array<{ username: string; loginId: string }> = []
    readonly invalidated: Array<{ username: string; source: string }> = []
    readonly cleared: string[] = []

    async create(username: string, loginId: string): Promise<void> {
        this.created.push({ username, loginId })
        this.sessions.set(username, loginId)
    }

    async isAuthenticated(username: string): Promise<boolean> {
        return this.sessions.has(username)
    }

    async loginIdFor(username: string): Promise<string | null> {
        return this.sessions.get(username) ?? null
    }

    async invalidate(username: string, source: string): Promise<boolean> {
        this.invalidated.push({ username, source })
        return this.sessions.delete(username)
    }

    async listAuthenticated(): Promise<string[]> {
        return [...this.sessions.keys()]
    }

    async clearAll(source: string): Promise<number> {
        this.cleared.push(source)
        const n = this.sessions.size
        this.sessions.clear()
        return n
    }
}
