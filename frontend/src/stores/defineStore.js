import { effectScope, reactive } from 'vue'

// A store is made the first time it is used and shared after that. Like a
// Pinia setup store: the refs it returns are unwrapped on the store object
// (`auth.user`, not `auth.user.value`), and its computeds and watchers live
// in their own scope, so they keep working when the component that first
// used the store unmounts.
export function defineStore(setup) {
  let store
  return () => (store ??= effectScope(true).run(() => reactive(setup())))
}
