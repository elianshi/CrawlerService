import pluginVue from 'eslint-plugin-vue'
import tsEslint from '@vue/eslint-config-typescript'
import prettier from '@vue/eslint-config-prettier'
import globals from 'globals'

export default [
  {
    ignores: [
      'dist/**',
      'coverage/**',
      'node_modules/**',
      'src/api/generated/**',
      'package-lock.json',
    ],
  },
  ...pluginVue.configs['flat/recommended'],
  ...pluginVue.configs['flat/strongly-recommended'],
  ...tsEslint({
    tsconfigRootDir: import.meta.dirname,
    additionalTypescriptConfig: [
      {
        rules: {
          '@typescript-eslint/no-explicit-any': 'warn',
          '@typescript-eslint/consistent-type-imports': ['error', { prefer: 'type-imports' }],
        },
      },
    ],
  }),
  {
    files: ['**/*.{ts,vue}'],
    languageOptions: {
      globals: { ...globals.browser, ...globals.node },
    },
    rules: {
      'vue/multi-word-component-names': 'off',
      'vue/attributes-order': 'error',
      'vue/no-unused-refs': 'error',
      'vue/require-v-for-key': 'error',
      'vue/valid-v-for': 'error',
      'vue/no-v-html': 'error',
      'vue/this-in-template': 'error',
      'vue/prefer-template': 'error',
      'vue/block-order': ['error', { order: ['script', 'template', 'style'] }],
      'vue/component-name-in-template-casing': ['error', 'PascalCase'],
      'vue/define-macros-order': [
        'error',
        { order: ['defineOptions', 'defineProps', 'defineEmits'] },
      ],
      '@typescript-eslint/no-unused-vars': ['error', { argsIgnorePattern: '^_' }],
      eqeqeq: ['error', 'smart'],
      'no-console': ['warn', { allow: ['warn', 'error'] }],
    },
  },
  {
    files: ['tests/**/*.{ts,vue}', 'src/**/*.spec.ts'],
    languageOptions: {
      globals: { ...globals.browser },
    },
    rules: {
      'no-console': 'off',
    },
  },
  // @vue/eslint-config-prettier v10 导出的是对象配置（plugins/rules），不是函数
  prettier,
]
