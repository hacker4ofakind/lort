const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/

/** What's wrong with an email address, or undefined. */
export const emailProblem = (email: string) => (EMAIL.test(email.trim()) ? undefined : "Enter an email address like name@example.com.")
