# Frontend slimming plan

Status: done · 2026-12-13 · items 1–5 are commits `78ee6df` to `a59c5d5` on `go-rewrite`; item 7 is `bcd60fb`

## Result

| What | Before | After |
|---|---|---|
| JS that the first page loads | 272 kB, 90 kB gzipped | 163 kB, 59 kB gzipped |
| Settings and its tabs | in the first bundle | separate chunks, 0.3–22 kB each, loaded when opened |
| CSS | 48 kB, 10.7 kB gzipped | 47 kB, 10.6 kB gzipped |
| `node_modules` (`npm ci`) | 159 MB | 97 MB |
| `node_modules` in the Docker build | 159 MB | 60 MB (`npm ci --omit=dev`, see item 6) |
| Runtime dependencies | vue, vue-router, pinia, lucide-vue-next | vue |

Notes on what changed from the plan:

- Item 3: the redesign had already replaced the favicon code, so only the icons were left. The app now uses 48 icons. `CircleAlert` and `TriangleAlert` became their aliases `AlertCircle` and `AlertTriangle`.
- Item 4: `src/stores/defineStore.js` makes each store in a detached effect scope, as Pinia did. Without that, a store's computeds stop when the component that first used the store unmounts.
- Item 6 (added): Vite, its Vue plugin and Tailwind moved to `dependencies`. `devDependencies` holds only oxlint and oxfmt, so the Docker build skips them with `npm ci --omit=dev`.

- Item 7 (added later, by decision on 2026-12-13, which replaces the "keep vue-router" constraint): `src/router/router.js` replaces vue-router. It supports only what the app uses: fixed paths without parameters, one `beforeEach` guard, `onBeforeRouteLeave`, `<router-link>` and `<router-view>`. Add features there only when a page needs them. `NavBar.vue` and `Dropdown.vue` were unused and were removed.

The rest of the JS is the Vue runtime, which stays.

Goal: fewer dependencies, and less JavaScript for the browser to load at startup. Each item below can be done and committed on its own.

## Constraints

- Keep Vue and Tailwind v4. Do not rewrite or replace the framework. (vue-router was in this list at first; see item 7.)
- The UI must look and behave the same after each change.
- The production result is more important than developer tools. It is acceptable to lose Vue devtools support for the stores.
- A small amount of local code is better than a dependency, if the code stays simple.
- Keep the CSP rules: no inline `<script>` or `<style>`, and images only from `'self'` and `data:`.

## Starting point

| What | Value |
|---|---|
| `npm run build` | about 0.33 s (Vite 8 already uses Rolldown and Oxc) |
| JS bundle | one file, 268 kB, 83 kB gzipped |
| CSS bundle | 60 kB, 10 kB gzipped |
| `node_modules` | 154 MB, of which `lucide-vue-next` is 38 MB |

The build is already fast, so these items do not try to make it faster. The Vue runtime is most of the JS bundle, and it stays.

## 1. Remove unused packages and files

- Remove `autoprefixer` and `postcss` from `devDependencies`. There is no PostCSS config, and `@tailwindcss/vite` already adds vendor prefixes. This also removes `browserslist` and `caniuse-lite`. Vite still installs `postcss` for its own use. That is expected.
- Delete `frontend/tailwind.config.js`. It is a Tailwind v3 file in CommonJS format. Tailwind v4 does not read it, because `src/style.css` has no `@config` line. The theme is set in `style.css` (`@theme`, `@custom-variant dark`).

Check: the build output CSS is the same size, and the dark mode and the theme colours still work.

## 2. Split the bundle by route

At the moment `src/router/index.js` imports all views, so the login page also downloads the admin screens.

- In `src/router/index.js`, load the views with `component: () => import('@/views/...')`. Keep `HomeView` and `LoginView` as static imports, because most visits start on one of them.
- In `src/views/SettingsView.vue`, load the tab components (`AccountSettings`, `SecuritySettings`, `UsersSettings`, `YtdlpSettings`, `AuditLogSettings`) with `defineAsyncComponent`. These are about 2,800 of the 7,500 source lines, and `UsersSettings` and `AuditLogSettings` are for admins only.
- `main.js` mounts the app after `router.isReady()`, so the first lazy route is loaded before the loading overlay is removed. Do not change that order.

Check: `vite build` makes several JS chunks, and the chunk that the login page loads is smaller than 268 kB. Open every route and every settings tab once.

## 3. Replace `lucide-vue-next` with local SVG icons

The app uses 44 icons from a 38 MB package. They are imported in 22 files:

```
AlertCircle AlertTriangle ArrowLeft ArrowUp Ban Check CheckCircle2 ChevronDown
ChevronLeft ChevronRight ChevronUp ChevronsUpDown Clock Compass ContactRound
Download ExternalLink Eye EyeOff Folder FolderPlus FolderSearch HardDrive Home
Inbox Info Loader2 LogOut Menu Moon Pencil RefreshCw RotateCcw ScrollText
Settings Shield ShieldAlert ShieldCheck Sun Tornado Trash2 Users X XCircle
```

- Add `src/icons/index.js`. It exports one small functional component per icon, with the same names as now. Each component renders `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` with the Lucide path data. Lucide is ISC licensed, so keep its licence notice in the file.
- Change `from 'lucide-vue-next'` to `from '@/icons'`. Components are also used through `<component :is>` (in `JobCard`, `SettingsView`, `PasswordInput`, `DownloadParams`, and `BRAND_ICON` in `SideBar`, `NavBar` and `TopBar`). This works unchanged if the exports are components.
- The current icons accept `class`, `size`, `color` and `stroke-width`. Search for these props, and support only the ones that are used.
- Delete `src/utils/favicon.js` and the `setLucideFavicon(BRAND_ICON)` call in `src/router/index.js`. At the moment it mounts a second Vue app on each page load only to make the favicon. Add `public/favicon.svg` (the Tornado icon, white stroke as now) and point `index.html` to it. The CSP allows `img-src 'self'`.
- Remove `lucide-vue-next` from `dependencies`.

Check: every icon still shows with the correct size and colour, including the spinning `Loader2`. The favicon shows in the tab.

## 4. Replace Pinia with plain module-level stores

The three stores (`auth`, `jobs`, `ytdlp`) are already setup stores, so each one converts with few changes.

- Keep the names `useAuthStore`, `useJobsStore` and `useYtdlpStore`, so the components do not change. Each one makes its state the first time it is called, and returns the same object every time after that:

  ```js
  let store
  export function useJobsStore() {
    return (store ??= createJobsStore())
  }
  ```

  Making the state on the first call (not when the module is imported) keeps the current order. `jobs` calls `useAuthStore()` and `useYtdlpStore()` inside its setup, and `main.js` calls `useAuthStore()` from the unauthorized handler.
- Return `reactive({ ...refs, ...functions })` or keep returning refs. Use the same style that the components expect now. Pinia unwraps refs on the store object, so `auth.user` must stay a value, not a ref. `reactive()` gives the same behaviour.
- Search for `storeToRefs`, `$reset`, `$patch` and `$subscribe`. Replace each use, if there are any.
- Remove `createPinia()` from `main.js`, and remove `pinia` from `dependencies`.

Check: log in, log out, the session-revoked event, auto-download, and the yt-dlp banner all behave as before.

## 5. Turn off the Vue Options API

All components use `<script setup>`, so the Options API is not used. In `vite.config.js` add:

```js
define: { __VUE_OPTIONS_API__: 'false' },
```

Measured: the JS bundle goes from 268 kB to 264 kB (81.2 kB gzipped instead of 82.7 kB).

Check: the app has no console warnings, and the pages work.

## Not done, on purpose

- **Vite+ (`vite-plus`).** It does not make the build faster than Vite 8 does now, and it installs Vitest and browser testing packages that this project does not use. Look at it again if frontend tests are added.
- **vue-router 4.6 instead of 5.** Version 4.6 has fewer install-time dependencies, but it is the older major version. The runtime is the same, so the benefit is small.
