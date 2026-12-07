<script setup>
import { computed, nextTick, ref, watch } from 'vue'

import FullCalendar from '@fullcalendar/vue3'

import { buildCalendarOptions } from '../lib/calendarOptions.js'
import { dayLoads, scrollTimeFor, weekRangeMs } from '../lib/weekView.js'

// Week grid built on FullCalendar v6 (timegrid + interaction).
const props = defineProps({
  occurrences: { type: Array, default: () => [] },
  // calendarColors is { calendarId: swatch }: external events wear the colour
  // of the calendar they belong to.
  calendarColors: { type: Object, default: () => ({}) },
  initialDate: { type: [String, Number, Date], default: undefined },
})

const emit = defineEmits([
  'open-menu',
  'open-series',
  'open-detail',
  'create-at',
  'override',
  'reset',
  'range-change',
])

const calendarRef = ref(null)

// Day loads drive the load strip of the custom day headers.
const loads = computed(() => dayLoads(props.occurrences))

// Visible week + the landing scroll: a 06:30 first meeting must not open on
// 08:00. scrollTimeFor falls back to SCROLL_TIME_DEFAULT for late weeks.
const weekRange = computed(() => weekRangeMs(props.initialDate || Date.now()))
const scrollTime = computed(() => scrollTimeFor(props.occurrences, weekRange.value))

const options = computed(() =>
  buildCalendarOptions({
    occurrences: props.occurrences,
    calendarColors: props.calendarColors,
    loads: loads.value,
    initialDate: props.initialDate,
    scrollTime: scrollTime.value,
    handlers: {
      overrideOccurrence: (id, payload) => emit('override', { id, payload }),
      resetOccurrence: (id) => emit('reset', { id }),
      openMenu: (payload) => emit('open-menu', payload),
      openSeries: (occurrence) => emit('open-series', occurrence),
      openDetail: (occurrence) => emit('open-detail', occurrence),
      createAt: (draft) => emit('create-at', draft),
      rangeChange: (range) => emit('range-change', range),
    },
  }),
)

function api() {
  return calendarRef.value?.getApi?.() || null
}

// The scrollTime option only applies when the view is rendered; when a week's
// occurrences arrive afterwards (or another week is opened), re-scroll once the
// earliest meeting is known. The same-target case keeps the user's manual scroll.
watch([scrollTime, () => props.initialDate], ([value]) => {
  nextTick(() => api()?.scrollToTime?.(value))
})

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
