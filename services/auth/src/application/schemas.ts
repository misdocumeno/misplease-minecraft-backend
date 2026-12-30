import { z } from 'zod'

/**
 * Shared credential rules for registers, password resets and unregisters.
 *
 * Anchored + newline-free: in JS `^...$` still matches before a trailing `\n`,
 * so an unanchored pattern (or a lone `$`) would accept `abc!!!` or `abc\n`.
 */
export const UsernameSchema = z
    .string()
    .regex(/^[a-zA-Z0-9_]{3,16}$/)
    .refine((value) => !/[\r\n]/.test(value))

/** 3+ printable ASCII characters, no whitespace. */
export const PasswordSchema = z
    .string()
    .regex(/^[!-~]{3,}$/)
    .refine((value) => !/[\r\n]/.test(value))
