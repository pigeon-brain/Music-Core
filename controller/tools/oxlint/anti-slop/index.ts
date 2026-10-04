import { eslintCompatPlugin } from '@oxlint/plugins'
import { noArrayFilterMapRule } from './rules/no-array-filter-map.ts'
import { noReduceAccumulatorCopyRule } from './rules/no-reduce-accumulator-copy.ts'
import { noChainedTypeAssertionsRule } from './rules/no-chained-type-assertions.ts'

// Music Core's selected development checks; upstream rules are preserved verbatim.
export default eslintCompatPlugin({
  meta: { name: 'anti-slop' },
  rules: {
    'no-array-filter-map': noArrayFilterMapRule,
    'no-reduce-accumulator-copy': noReduceAccumulatorCopyRule,
    'no-chained-type-assertions': noChainedTypeAssertionsRule,
  },
})
