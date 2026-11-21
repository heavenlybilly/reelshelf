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
const setupToken = ref('');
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
        setupToken: setupToken.value,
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
          :size="28"
          v-if="isSetup"
        />
        <KeyRound
          :size="28"
          v-else
        />
      </div>
      <h1>{{ title }}</h1>
      <p class="auth-description">
        {{ description }}
      </p>
      <form @submit.prevent="submit">
        <label for="username">Имя пользователя</label>
        <input
          autocomplete="username"
          id="username"
          minlength="3"
          name="username"
          pattern="[a-zA-Z0-9._-]+"
          required
          type="text"
          v-model.trim="username"
        />
        <label for="password">Пароль</label>
        <input
          :autocomplete="isSetup ? 'new-password' : 'current-password'"
          id="password"
          minlength="12"
          name="password"
          required
          type="password"
          v-model="password"
        />
        <template v-if="isSetup">
          <label for="setup-token">Код первоначальной настройки</label>
          <input
            autocomplete="off"
            id="setup-token"
            minlength="24"
            name="setup-token"
            required
            type="password"
            v-model="setupToken"
          />
          <p class="field-help">
            Код находится в
            <code>ADMIN_SETUP_TOKEN</code>
            вашего файла
            <code>.env</code>
            .
          </p>
        </template>
        <p
          class="form-error"
          role="alert"
          v-if="error"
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
