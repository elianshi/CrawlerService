<script setup lang="ts">
import { RouterLink } from 'vue-router'
import CsButton from '../components/base/CsButton.vue'
import CsEmptyState from '../components/base/CsEmptyState.vue'
import { texts } from '../i18n/texts'
</script>

<template>
  <div class="py-[var(--space-8)]">
    <CsEmptyState title="页面不存在" description="链接可能已失效。" data-testid="u1-not-found">
      <template #actions>
        <RouterLink to="/">
          <CsButton variant="primary">{{ texts.u1.notFound.action }}</CsButton>
        </RouterLink>
      </template>
    </CsEmptyState>
  </div>
</template>
