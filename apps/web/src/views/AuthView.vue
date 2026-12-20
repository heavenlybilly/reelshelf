<script lang="ts" setup>
import { computed, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { Clapperboard, KeyRound, LogIn, ShieldCheck } from 'lucide-vue-next';
import Button from '@/components/ui/button/Button.vue';
import { login, setup, useAuthState } from '@/api/auth';

const auth = useAuthState();
const route = useRoute();
const router = useRouter();
const username = ref('admin');
const password = ref('');
const setupSecret = ref('');
const error = ref('');
const isSubmitting = ref(false);
const isSetup = computed(() => route.name === 'setup');
const title = computed(() => {
  return isSetup.value ? 'Создание администратора' : 'Вход';
});
const description = computed(() => {
  if (isSetup.value) {
    return 'Создайте единственную учётную запись владельца медиатеки.';
  }

  return 'Войдите, чтобы открыть домашнюю медиатеку.';
});
const submitLabel = computed(() => {
  if (isSubmitting.value) {
    return 'Подождите…';
  }

  return isSetup.value ? 'Создать администратора' : 'Войти';
});

async function submit(): Promise<void> {
  error.value = '';
  isSubmitting.value = true;

  try {
    if (isSetup.value) {
      await setup({
        password: password.value,
        setupSecret: setupSecret.value,
        username: username.value,
      });
    } else {
      await login({
        password: password.value,
        username: username.value,
      });
    }

    const redirect =
      typeof route.query.redirect === 'string' &&
      route.query.redirect.startsWith('/')
        ? route.query.redirect
        : '/';
    await router.replace(redirect);
  } catch (submitError) {
    error.value =
      submitError instanceof Error
        ? submitError.message
        : 'Не удалось выполнить вход.';
  } finally {
    isSubmitting.value = false;
  }
}
</script>

<template>
  <main class="auth-page">
    <section class="auth-card">
      <div class="auth-brand">
        <span class="brand-icon">
          <Clapperboard :size="23" />
        </span>
        <span>
          reel
          <span class="brand-light">shelf</span>
          <span class="brand-dot">.</span>
        </span>
      </div>
      <div class="auth-icon">
        <ShieldCheck
          v-if="isSetup"
          :size="28"
        />
        <KeyRound
          v-else
          :size="28"
        />
      </div>
      <h1>{{ title }}</h1>
      <p class="auth-description">
        {{ description }}
      </p>
      <form @submit.prevent="submit">
        <label for="username">Имя пользователя</label>
        <input
          id="username"
          v-model.trim="username"
          autocomplete="username"
          minlength="3"
          name="username"
          pattern="[a-zA-Z0-9._-]+"
          required
          type="text"
        />
        <label for="password">Пароль</label>
        <input
          id="password"
          v-model="password"
          :autocomplete="isSetup ? 'new-password' : 'current-password'"
          :minlength="isSetup ? 12 : undefined"
          :maxlength="isSetup ? 1024 : 4096"
          name="password"
          required
          type="password"
        />
        <template v-if="isSetup">
          <label for="setup-secret">Секрет первичной настройки</label>
          <input
            id="setup-secret"
            v-model.trim="setupSecret"
            autocomplete="off"
            maxlength="4096"
            name="setupSecret"
            required
            type="text"
          />
          <p class="auth-description">
            Выполните на сервере команду reelshelf setup-secret и введите
            полученный одноразовый секрет.
          </p>
        </template>
        <p
          v-if="error"
          class="form-error"
          role="alert"
        >
          {{ error }}
        </p>
        <Button
          class="auth-submit"
          :disabled="isSubmitting"
          type="submit"
        >
          <LogIn :size="17" />
          {{ submitLabel }}
        </Button>
      </form>
      <p class="auth-footnote">
        {{ auth.setupRequired ? 'Первичная настройка' : 'Защищённая сессия' }}
      </p>
    </section>
  </main>
</template>
