import js from '@eslint/js';
import tseslint from 'typescript-eslint';
import vue from 'eslint-plugin-vue';
import attributeOrder from './tools/eslint/vue-attribute-order.mjs';

export default tseslint.config(
  {
    ignores: [
      '**/dist/**',
      '**/node_modules/**',
      'playwright-report/**',
      'test-results/**',
    ],
  },
  js.configs.recommended,
  ...tseslint.configs.recommended,
  ...vue.configs['flat/essential'],
  {
    rules: {
      curly: ['error', 'all'],
      'no-nested-ternary': 'error',
      'object-curly-newline': [
        'error',
        {
          ObjectExpression: 'always',
          ObjectPattern: {
            multiline: true,
          },
          ImportDeclaration: {
            multiline: true,
          },
          ExportDeclaration: {
            multiline: true,
          },
        },
      ],
      'brace-style': [
        'error',
        '1tbs',
        {
          allowSingleLine: false,
        },
      ],
      'padding-line-between-statements': [
        'error',
        {
          blankLine: 'always',
          prev: 'import',
          next: '*',
        },
        {
          blankLine: 'any',
          prev: 'import',
          next: 'import',
        },
        {
          blankLine: 'always',
          prev: '*',
          next: 'return',
        },
        {
          blankLine: 'always',
          prev: '*',
          next: ['if', 'for', 'try'],
        },
      ],
    },
  },
  {
    files: ['**/*.vue'],
    plugins: {
      project: {
        rules: {
          'vue-attribute-order': attributeOrder,
        },
      },
    },
    languageOptions: {
      parserOptions: {
        parser: tseslint.parser,
      },
    },
    rules: {
      'vue/multi-word-component-names': 'off',
      'project/vue-attribute-order': 'error',
      'vue/block-tag-newline': 'error',
      'vue/html-self-closing': [
        'error',
        {
          html: {
            void: 'always',
            normal: 'always',
            component: 'always',
          },
        },
      ],
      'no-undef': 'off',
    },
  },
);
