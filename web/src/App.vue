<script setup lang="ts">
import { RouterView } from 'vue-router'
import AppHeader from './components/layout/AppHeader.vue'
</script>

<template>
  <a class="skip-link" href="#main">跳到主内容</a>
  <AppHeader />
  <main
    id="main"
    class="mx-auto w-full px-[var(--gutter-sm)] lg:px-[var(--gutter-lg)]"
    style="max-width: var(--content-max)"
  >
    <RouterView />
  </main>
</template>
