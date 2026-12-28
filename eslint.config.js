'use strict';
const js = require('@eslint/js');
const globals = require('globals');

module.exports = [
  { ignores: ['node_modules/**', '.claude/**', 'design-proposals/**', 'feature-showcase/**', 'build/**', 'release/**', 'dist/**', 'data/**', 'ui/vendor.js', 'ui/xterm.js', 'ui/addon-fit.js', 'test/e2e/.browsers/**'] },
  js.configs.recommended,
  { rules: { 'no-empty': ['error', { allowEmptyCatch: true }], 'no-control-regex': 'off', 'no-useless-escape': 'off', 'no-unused-vars': ['error', { args: 'none', caughtErrors: 'none', varsIgnorePattern: '^_' }] } },
  { files: ['eslint.config.js'], languageOptions: { sourceType: 'commonjs', globals: globals.node } },
  { files: ['ui/**/*.js', 'ui/**/*.mjs'], languageOptions: { sourceType: 'module', globals: globals.browser } },
  { files: ['ui/desktop-bridge.js'], languageOptions: { sourceType: 'script', globals: globals.browser } },
  { files: ['ui/**/*.test.mjs'], languageOptions: { globals: globals.node } },
  { files: ['scripts/**/*.mjs'], languageOptions: { sourceType: 'module', globals: globals.node } },
  { files: ['test/**/*.mjs'], languageOptions: { sourceType: 'module', globals: globals.node } },
  { files: ['internal/**/*.js'], languageOptions: { sourceType: 'script', globals: globals.browser } },
];
