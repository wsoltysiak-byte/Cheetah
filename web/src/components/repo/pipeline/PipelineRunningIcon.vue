<template>
  <CheetahIcon class="cheetah h-15" />
</template>

<script lang="ts" setup>
import CheetahIcon from '~/assets/cheetah.svg?component';
</script>

<style scoped>
@reference '~/tailwind.css';

@keyframes dash {
  0% {
    transform: translateX(0);
  }
  20% {
    transform: translateX(12%);
  }
  40% {
    transform: translateX(0);
  }
  100% {
    transform: translateX(0);
  }
}

.cheetah :deep(path) {
  animation: dash 1.1s ease-in-out infinite;
  @apply fill-wp-text-100;
}
</style>
