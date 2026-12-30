import { z } from 'zod'
import { AuthService } from '@/domain/services/AuthService'
import { CaseSensitivityUsernamePolicy } from '@/domain/policies/CaseSensitivityUsernamePolicy'
import { UsernameSchema } from './schemas'

type UnregisterResult = { type: 'Success'; username: string } | { type: 'InvalidCredentials' } | { type: 'NotFound' }

const Schema = z.object({ username: UsernameSchema })

/**
 * Deletes the player's login row (auth.players) and nothing else: no session,
 * no player data, no LuckPerms, no world files. The uuid is derived from the
 * username, so registering the same username again yields the same identity.
 */
export class UnregisterUseCase {
    constructor(
        private readonly authService: AuthService,
        private readonly casePolicy: CaseSensitivityUsernamePolicy,
    ) {}

    async execute(username: string): Promise<UnregisterResult> {
        const parsed = Schema.safeParse({ username })
        if (!parsed.success) return { type: 'InvalidCredentials' }

        const casing = await this.casePolicy.check(username)
        if (casing.type === 'NotFound') return { type: 'NotFound' }

        const canonical = casing.type === 'WrongCase' ? casing.correctUsername : username
        const ok = await this.authService.unregister(canonical)
        return ok ? { type: 'Success', username: canonical } : { type: 'NotFound' }
    }
}
