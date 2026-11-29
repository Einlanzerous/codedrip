import pluginVue from 'eslint-plugin-vue'
import { defineConfigWithVueTs, vueTsConfigs } from '@vue/eslint-config-typescript'

export default defineConfigWithVueTs(
  { name: 'app/files-to-lint', files: ['**/*.{ts,mts,vue}'] },
  { name: 'app/files-to-ignore', ignores: ['node_modules/**'] },
  pluginVue.configs['flat/recommended'],
  vueTsConfigs.recommended,
  {
    name: 'app/csp',
    rules: {
      // style-src 'self': Vue stringifies static runs into innerHTML, and a static
      // style attribute in one is an inline style the CSP blocks. :style is fine.
      'vue/no-static-inline-styles': 'error',
      'vue/no-v-html': 'error',
      // Formatting is not linted here.
      'vue/max-attributes-per-line': 'off',
      'vue/singleline-html-element-content-newline': 'off',
      'vue/html-self-closing': 'off',
    },
  },
)
