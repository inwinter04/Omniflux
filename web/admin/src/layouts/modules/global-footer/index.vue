<script setup lang="ts">
defineOptions({
  name: 'GlobalFooter'
});
</script>

<template>
  <DarkModeContainer class="h-full flex-center">
    <a href="#" target="_blank" rel="noopener noreferrer">
      {{ $t('system.enterpriseAiControlPlane') }}
    </a>
  </DarkModeContainer>
</template>

<style scoped></style>
