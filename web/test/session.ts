import { pb } from "@/lib/pocketbase"

/** A token PocketBase's isValid accepts: a JWT whose exp is an hour away. */
export function fakeToken(payload: object = {}) {
  const part = (v: object) => btoa(JSON.stringify(v)).replace(/=+$/, "")
  return `${part({ alg: "HS256" })}.${part({ exp: Math.floor(Date.now() / 1000) + 3600, ...payload })}.sig`
}

export const person = (over: object = {}) => ({ id: "u1", collectionName: "users", name: "Mara", email: "mara@example.com", verified: false, ...over })

/** Signs a board user in without a server. */
export function signIn(over: object = {}) {
  pb.authStore.save(fakeToken(), person(over) as never)
}
