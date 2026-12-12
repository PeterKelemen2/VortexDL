<script setup>
import { computed } from 'vue'
import {
  ChevronUp,
  ChevronDown,
  ChevronsUpDown,
  ChevronLeft,
  ChevronRight,
  Loader2,
} from 'lucide-vue-next'

const props = defineProps({
  /** Column definitions: { key, label, sortable?, align?, width?, headerClass?, cellClass? } */
  columns: { type: Array, required: true },
  /** Array of row objects. */
  rows: { type: Array, default: () => [] },
  /** Property name or function returning a unique key per row. */
  rowKey: { type: [String, Function], default: 'id' },
  loading: { type: Boolean, default: false },
  emptyText: { type: String, default: 'No records found.' },
  loadingText: { type: String, default: 'Loading…' },
  // Pagination (controlled by parent for server-side data).
  page: { type: Number, default: 1 },
  totalPages: { type: Number, default: 1 },
  pageSize: { type: Number, default: 10 },
  pageSizeOptions: { type: Array, default: () => [5, 10, 20, 50] },
  showPagination: { type: Boolean, default: true },
  // Sorting state (use with v-model:sort-key / v-model:sort-dir).
  sortKey: { type: String, default: '' },
  sortDir: { type: String, default: 'asc' }, // 'asc' | 'desc'
})

const emit = defineEmits([
  'update:page',
  'update:pageSize',
  'update:sortKey',
  'update:sortDir',
  'sort',
  'row-click',
])

function keyFor(row, index) {
  if (typeof props.rowKey === 'function') return props.rowKey(row)
  return row?.[props.rowKey] ?? index
}

function valueFor(row, column) {
  return column.key.split('.').reduce((acc, part) => (acc == null ? acc : acc[part]), row)
}

function alignClass(align) {
  if (align === 'right') return 'text-right'
  if (align === 'center') return 'text-center'
  return 'text-left'
}

function onSort(column) {
  if (!column.sortable) return
  let nextDir = 'asc'
  if (props.sortKey === column.key) {
    nextDir = props.sortDir === 'asc' ? 'desc' : 'asc'
  }
  emit('update:sortKey', column.key)
  emit('update:sortDir', nextDir)
  emit('sort', { key: column.key, dir: nextDir })
}

const isEmpty = computed(() => !props.loading && props.rows.length === 0)

function goToPage(target) {
  if (target < 1 || target > props.totalPages || target === props.page) return
  emit('update:page', target)
}

// Ties the "Rows per page" label to its select.
const pageSizeId = `data-table-page-size-${Math.random().toString(36).slice(2, 9)}`

function onPageSizeChange(event) {
  emit('update:pageSize', Number(event.target.value))
}
</script>

<template>
  <div>
    <div class="overflow-x-auto">
      <table class="min-w-full">
        <thead>
          <tr class="border-b border-line">
            <th
              v-for="column in columns"
              :key="column.key"
              scope="col"
              class="px-4 py-3 text-xs font-bold text-muted select-none"
              :class="[alignClass(column.align), column.headerClass]"
              :style="column.width ? { width: column.width } : undefined"
              :aria-sort="
                column.sortable
                  ? sortKey === column.key
                    ? sortDir === 'asc'
                      ? 'ascending'
                      : 'descending'
                    : 'none'
                  : undefined
              "
            >
              <button
                v-if="column.sortable"
                type="button"
                class="-mx-1 inline-flex items-center gap-1 rounded px-1 py-1 font-bold hover:text-ink"
                :class="column.align === 'right' ? 'flex-row-reverse' : ''"
                @click="onSort(column)"
              >
                {{ column.label }}
                <ChevronUp
                  v-if="sortKey === column.key && sortDir === 'asc'"
                  class="h-3.5 w-3.5"
                  aria-hidden="true"
                />
                <ChevronDown
                  v-else-if="sortKey === column.key && sortDir === 'desc'"
                  class="h-3.5 w-3.5"
                  aria-hidden="true"
                />
                <ChevronsUpDown v-else class="h-3.5 w-3.5 opacity-60" aria-hidden="true" />
              </button>
              <template v-else>{{ column.label }}</template>
            </th>
          </tr>
        </thead>
        <tbody class="divide-y divide-line">
          <tr v-if="loading && rows.length === 0">
            <td :colspan="columns.length" class="px-4 py-10">
              <p class="flex items-center justify-center gap-2 text-sm text-muted" role="status">
                <Loader2 class="spin h-4 w-4" aria-hidden="true" />
                {{ loadingText }}
              </p>
            </td>
          </tr>
          <tr v-else-if="isEmpty">
            <td :colspan="columns.length" class="px-4 py-10 text-center text-sm text-muted">
              <slot name="empty">{{ emptyText }}</slot>
            </td>
          </tr>
          <tr
            v-for="(row, index) in rows"
            v-else
            :key="keyFor(row, index)"
            class="align-top transition-colors hover:bg-sunken"
            @click="emit('row-click', row)"
          >
            <td
              v-for="column in columns"
              :key="column.key"
              class="px-4 py-3 text-sm text-ink"
              :class="[alignClass(column.align), column.cellClass]"
            >
              <slot :name="`cell-${column.key}`" :row="row" :value="valueFor(row, column)">
                {{ valueFor(row, column) }}
              </slot>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div
      v-if="showPagination && totalPages > 0"
      class="flex flex-wrap items-center justify-between gap-3 border-t border-line px-4 py-3"
    >
      <div class="flex items-center gap-2">
        <label :for="pageSizeId" class="mb-0 font-normal text-muted">Rows per page</label>
        <select :id="pageSizeId" :value="pageSize" class="num w-auto" @change="onPageSizeChange">
          <option v-for="option in pageSizeOptions" :key="option" :value="option">
            {{ option }}
          </option>
        </select>
      </div>

      <div class="flex items-center gap-2">
        <span class="num text-[0.8125rem] text-muted">Page {{ page }} of {{ totalPages }}</span>
        <div class="flex items-center gap-1">
          <button
            type="button"
            class="btn btn-ghost btn-icon btn-sm"
            :disabled="page <= 1"
            aria-label="Previous page"
            @click="goToPage(page - 1)"
          >
            <ChevronLeft class="h-4 w-4" aria-hidden="true" />
          </button>
          <button
            type="button"
            class="btn btn-ghost btn-icon btn-sm"
            :disabled="page >= totalPages"
            aria-label="Next page"
            @click="goToPage(page + 1)"
          >
            <ChevronRight class="h-4 w-4" aria-hidden="true" />
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
