<script setup>
import { computed } from 'vue'

import { menuItemsFor } from '../lib/calendarModel.js'

// Five-item menu of a local occurrence (PLAN 8.1).
const props = defineProps({
  occurrence: { type: Object, required: true },
  x: { type: Number, default: 0 },
  y: { type: Number, default: 0 },
})

const emit = defineEmits(['action', 'close'])

const items = computed(() => menuItemsFor(props.occurrence))
const style = computed(() => ({
  left: `${Math.max(8, props.x)}px`,
  top: `${Math.max(8, props.y)}px`,
}))

function choose(item) {
  if (item.disabled) return
  emit('action', item.id)
}

// A click anywhere else closes the menu.
function onBackdrop() {
  emit('close')
}
</script>

<template>
  <div class="oc-menu-backdrop" data-testid="occurrence-menu-backdrop" @click="onBackdrop"></div>
  <div class="oc-menu" :style="style" data-testid="occurrence-menu">
    <p class="oc-menu-title">{{ occurrence.title }}</p>
    <button
      v-for="item in items"
      :key="item.id"
      type="button"
      class="oc-menu-item"
      :class="{ 'is-danger': item.danger, 'is-disabled': item.disabled }"
      :data-action="item.id"
      :disabled="item.disabled"
      @click="choose(item)"
    >
      {{ item.label }}
    </button>
  </div>
</template>
