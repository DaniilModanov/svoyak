import js from '@eslint/js';
import unicorn from 'eslint-plugin-unicorn';
import globals from 'globals';

export default [
  js.configs.recommended,
  unicorn.configs.recommended,
  {
    linterOptions: { reportUnusedDisableDirectives: 'error' },
    rules: {
      'no-unused-vars': 'error',
      eqeqeq: 'error',
      'no-implicit-globals': 'error',
      'prefer-const': 'error',
      'no-shadow': 'error',
      // Оба правила требуют JSDoc без «звёздочек» и всегда в несколько строк;
      // здесь привычный вид, который понимают tsc и редакторы.
      'unicorn/no-asterisk-prefix-in-documentation-comments': 'off',
      'unicorn/single-line-block-comment-style': 'off',
      complexity: ['error', 15],
      'max-lines-per-function': ['error', { max: 60, skipBlankLines: true, skipComments: true }],
    },
  },
  {
    files: ['web/static/**/*.js'],
    languageOptions: { globals: globals.browser, sourceType: 'module' },
  },
];
