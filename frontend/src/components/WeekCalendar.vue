<script setup>
import { computed, ref } from 'vue'

import FullCalendar from '@fullcalendar/vue3'

import { buildCalendarOptions } from '../lib/calendarOptions.js'
import { dayLoads } from '../lib/weekView.js'

// Week grid built on FullCalendar v6 (timegrid + interaction), PLAN 8.1.
const props = defineProps({
  occurrences: { type: Array, default: () => [] },
  // calendarColors is { calendarId: swatch }: external events wear the colour
  // of the calendar they belong to.
  calendarColors: { type: Object, default: () => ({}) },
  initialDate: { type: [String, Number, Date], default: undefined },
})

const emit = defineEmits(['open-menu', 'open-detail', 'create-at', 'override', 'reset', 'range-change'])

const calendarRef = ref(null)

// Day loads drive the load strip of the custom day headers.
const loads = computed(() => dayLoads(props.occurrences))

const options = computed(() =>
  buildCalendarOptions({
    occurrences: props.occurrences,
    calendarColors: props.calendarColors,
    loads: loads.value,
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
