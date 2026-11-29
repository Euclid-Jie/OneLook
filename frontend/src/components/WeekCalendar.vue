<script setup>
import { computed, ref } from 'vue'

import FullCalendar from '@fullcalendar/vue3'

import { buildCalendarOptions } from '../lib/calendarOptions.js'

// Week grid built on FullCalendar v6 (timegrid + interaction), PLAN 8.1.
const props = defineProps({
  occurrences: { type: Array, default: () => [] },
  initialDate: { type: [String, Number, Date], default: undefined },
})

const emit = defineEmits(['open-menu', 'open-detail', 'create-at', 'override', 'reset', 'range-change'])

const calendarRef = ref(null)

const options = computed(() =>
  buildCalendarOptions({
    occurrences: props.occurrences,
    initialDate: props.initialDate,
    handlers: {
      overrideOccurrence: (id, payload) => emit('override', { id, payload }),
      resetOccurrence: (id) => emit('reset', { id }),
      openMenu: (payload) => emit('open-menu', payload),
      openDetail: (occurrence) => emit('open-detail', occurrence),
      createAt: (draft) => emit('create-at', draft),
      rangeChange: (range) => emit('range-change', range),
    },
  }),
)

function api() {
  return calendarRef.value?.getApi?.() || null
}

defineExpose({
  prev: () => api()?.prev(),
  next: () => api()?.next(),
  today: () => api()?.today(),
  gotoDate: (date) => api()?.gotoDate(date),
  refetch: () => api()?.refetchEvents(),
})
</script>

<template>
  <div class="week-calendar" data-testid="week-calendar">
    <FullCalendar ref="calendarRef" :options="options" />
  </div>
</template>
