<script setup>
import { computed, reactive, ref } from 'vue'

import {
  PROJECT_COLORS,
  emptyProjectDraft,
  projectDraftFrom,
  validateProjectDraft,
} from '../lib/projectModel.js'
import { usePlannerStore } from '../stores/planner.js'

// Project management (方案 A): create / rename / recolour / reorder / archive /
// restore / delete. The mental model is a filing cabinet, not a filter:
//   - a project is an ARCHIVE folder; archiving it folds it away from the shelf
//     and from the "new plan" dropdown, but the week grid keeps showing every
//     plan (archived or not);
//   - deleting a project only unbinds it: 日程不会被删除，只会变回未分组.
const emit = defineEmits(['close'])

const store = usePlannerStore()

const drafts = reactive({})
const busyId = ref('')
const error = ref('')
const confirming = ref('') // project id waiting for the delete confirmation
const creating = reactive(emptyProjectDraft(store.projects))
const createError = ref('')

function draftFor(project) {
  if (!drafts[project.id]) drafts[project.id] = projectDraftFrom(project)
  return drafts[project.id]
}

const rows = computed(() =>
  store.projects
    .map((project) => ({
      project,
      draft: draftFor(project),
      label: project.name,
      dirty: isDirty(project),
    }))
    .sort((a, b) => Number(a.project.isArchived) - Number(b.project.isArchived)),
)

const archivedCount = computed(() => store.projects.filter((p) => p.isArchived).length)

function isDirty(project) {
  const draft = drafts[project.id]
  if (!draft) return false
  const before = projectDraftFrom(project)
  return (
    draft.name !== before.name ||
    draft.color !== before.color ||
    Number(draft.sortOrder) !== before.sortOrder
  )
}

async function save(project) {
  error.value = ''
  const draft = draftFor(project)
  const check = validateProjectDraft({
    name: draft.name,
    color: draft.color,
    sortOrder: draft.sortOrder,
    isArchived: project.isArchived,
  })
  if (!check.ok) {
    error.value = check.error
    return
  }
  busyId.value = project.id
  try {
    const updated = await store.updateProject(project.id, check.request)
    drafts[project.id] = projectDraftFrom(updated)
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    busyId.value = ''
  }
}

async function setArchived(project, isArchived) {
  error.value = ''
  const draft = projectDraftFrom(project)
  const check = validateProjectDraft({ ...draft, name: drafts[project.id]?.name ?? draft.name, isArchived })
  if (!check.ok) {
    error.value = check.error
    return
  }
  busyId.value = project.id
  try {
    const updated = await store.updateProject(project.id, check.request)
    drafts[project.id] = projectDraftFrom(updated)
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    busyId.value = ''
  }
}

function askDelete(project) {
  confirming.value = project.id
}

async function confirmDelete(project) {
  error.value = ''
  busyId.value = project.id
  try {
    await store.deleteProject(project.id)
    delete drafts[project.id]
    confirming.value = ''
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    busyId.value = ''
  }
}

async function create() {
  createError.value = ''
  const check = validateProjectDraft(creating)
  if (!check.ok) {
    createError.value = check.error
    return
  }
  busyId.value = '__new__'
  try {
    const created = await store.createProject(check.request)
    if (created && created.id) drafts[created.id] = projectDraftFrom(created)
    Object.assign(creating, emptyProjectDraft(store.projects))
    createError.value = ''
  } catch (err) {
    createError.value = err.message || String(err)
  } finally {
    busyId.value = ''
  }
}
</script>

<template>
  <div class="dialog-backdrop" @click.self="emit('close')">
    <section class="dialog dialog-projects" data-testid="project-dialog">
      <header class="dialog-head">
        <h2>项目归档</h2>
        <span class="dialog-count">{{ store.projects.length }} 个项目<span v-if="archivedCount">（{{ archivedCount }} 个已归档）</span></span>
        <button type="button" class="dialog-close" data-testid="project-close" @click="emit('close')">×</button>
      </header>

      <div class="dialog-body">
        <form class="project-create" data-testid="project-create" @submit.prevent="create()">
          <input v-model="creating.name" type="text" maxlength="60" placeholder="新项目名" data-testid="project-create-name" />
          <input v-model="creating.color" type="color" aria-label="颜色" />
          <input v-model.number="creating.sortOrder" type="number" class="project-order" aria-label="排序" title="排序（小的在前）" />
          <button type="submit" class="btn btn-compact" :disabled="busyId === '__new__'" data-testid="project-create-submit">
            {{ busyId === '__new__' ? '创建中…' : '新建' }}
          </button>
        </form>
        <p v-if="createError" class="notice notice-error">{{ createError }}</p>

        <ul v-if="rows.length" class="project-manage-list">
          <li
            v-for="row in rows"
            :key="row.project.id"
            class="project-manage-item"
            :data-project-id="row.project.id"
            :data-archived="row.project.isArchived ? 'true' : 'false'"
          >
            <div class="project-manage-main">
              <input v-model="row.draft.name" type="text" maxlength="60" :aria-label="`${row.project.name} 名称`" />
              <span v-if="row.project.isArchived" class="badge" data-testid="project-archived-badge">已归档</span>
              <input v-model="row.draft.color" type="color" :aria-label="`${row.project.name} 颜色`" />
              <input
                v-model.number="row.draft.sortOrder"
                type="number"
                class="project-order"
                :aria-label="`${row.project.name} 排序`"
                title="排序（小的在前）"
              />
            </div>
            <div class="project-manage-meta">
              <span class="project-series">{{ row.project.seriesCount }} 个系列</span>
              <button
                type="button"
                class="btn btn-ghost btn-compact"
                :disabled="busyId === row.project.id || !row.dirty"
                data-testid="project-save"
                @click="save(row.project)"
              >
                保存
              </button>
              <button
                v-if="!row.project.isArchived"
                type="button"
                class="btn btn-ghost btn-compact"
                :disabled="busyId === row.project.id"
                data-testid="project-archive"
                @click="setArchived(row.project, true)"
              >
                归档
              </button>
              <button
                v-else
                type="button"
                class="btn btn-ghost btn-compact"
                :disabled="busyId === row.project.id"
                data-testid="project-restore"
                @click="setArchived(row.project, false)"
              >
                恢复
              </button>
              <button
                type="button"
                class="btn btn-danger-outline btn-compact"
                :disabled="busyId === row.project.id"
                data-testid="project-delete"
                @click="askDelete(row.project)"
              >
                删除
              </button>
            </div>
            <div v-if="confirming === row.project.id" class="confirm-box" data-testid="project-confirm">
              <p>
                <strong>删除项目「{{ row.project.name }}」？</strong>
                日程不会被删除，只会变回未分组（{{ row.project.seriesCount }} 个系列保持原样）。
              </p>
              <div class="dialog-foot">
                <button
                  type="button"
                  class="btn btn-danger"
                  data-testid="project-confirm-yes"
                  :disabled="busyId === row.project.id"
                  @click="confirmDelete(row.project)"
                >
                  删除项目
                </button>
                <button type="button" class="btn btn-ghost" data-testid="project-confirm-no" @click="confirming = ''">
                  取消
                </button>
              </div>
            </div>
          </li>
        </ul>
        <p v-else class="muted" data-testid="project-empty">还没有项目。新建一个，把「更新净值」这类日程归到「净值」下。</p>

        <p v-if="error" class="notice notice-error">{{ error }}</p>
        <p class="dialog-hint">
          归档是收纳，不是筛选：归档的项目从侧栏收起、不再出现在新建计划的下拉里，但周视图依旧显示它的全部日程，随时可以恢复。允许重名，用 ID 区分。
        </p>
      </div>

      <footer class="dialog-foot">
        <button type="button" class="btn btn-ghost" @click="emit('close')">关闭</button>
      </footer>
    </section>
  </div>
</template>
