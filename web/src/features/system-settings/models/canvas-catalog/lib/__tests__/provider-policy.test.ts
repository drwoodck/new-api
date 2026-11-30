import { describe, expect, it } from 'vitest'

import {
  normalizeProviderIDs,
  parseGroupProviderPolicy,
  serializeGroupProviderPolicy,
  validateGroupProviderPolicyRows,
} from '../provider-policy'

describe('parseGroupProviderPolicy', () => {
  it('treats empty, null and invalid JSON as an empty table', () => {
    expect(parseGroupProviderPolicy('')).toEqual([])
    expect(parseGroupProviderPolicy('null')).toEqual([])
    expect(parseGroupProviderPolicy('{oops')).toEqual([])
    expect(parseGroupProviderPolicy('[]')).toEqual([])
  })

  it('normalizes providers and falls back to all for unknown modes', () => {
    const rows = parseGroupProviderPolicy(
      JSON.stringify({
        ' 外部vip3 ': { mode: 'ONLY', providers: [' builtin-paipu ', 'builtin-kungai', 'builtin-paipu'] },
        '外部vip1': { mode: 'deny', providers: ['builtin-kungai'] },
      })
    )

    expect(rows).toEqual([
      { group: '外部vip1', mode: 'all', providers: [] },
      { group: '外部vip3', mode: 'only', providers: ['builtin-kungai', 'builtin-paipu'] },
    ])
  })
})

describe('serializeGroupProviderPolicy', () => {
  it('drops providers for mode=all and empty names', () => {
    const raw = serializeGroupProviderPolicy([
      { group: ' 外部vip2 ', mode: 'all', providers: ['builtin-kungai'] },
      { group: '   ', mode: 'only', providers: ['builtin-kungai'] },
    ])
    expect(JSON.parse(raw)).toEqual({ 外部vip2: { mode: 'all' } })
  })

  it('round-trips a table without losing the policy', () => {
    const rows = [
      { group: '外部vip3', mode: 'only' as const, providers: ['builtin-kungai'] },
      { group: '外部vip1', mode: 'except' as const, providers: ['builtin-kungai'] },
    ]
    // 解析会按分组名排序(展示稳定),所以期望值也按同一顺序比较。
    const sorted = [...rows].sort((a, b) => a.group.localeCompare(b.group))
    expect(parseGroupProviderPolicy(serializeGroupProviderPolicy(rows))).toEqual(
      sorted
    )
  })
})

describe('validateGroupProviderPolicyRows', () => {
  it('rejects blank and duplicated group names', () => {
    expect(validateGroupProviderPolicyRows([{ group: ' ', mode: 'all', providers: [] }])).toBe(
      '分组名不能为空'
    )
    expect(
      validateGroupProviderPolicyRows([
        { group: 'vip', mode: 'all', providers: [] },
        { group: ' vip ', mode: 'all', providers: [] },
      ])
    ).toBe('分组名重复')
  })

  it('requires providers for only/except', () => {
    expect(
      validateGroupProviderPolicyRows([{ group: 'vip', mode: 'only', providers: [] }])
    ).toBe('选择「只允许」或「排除」时,必须填写至少一个供应商 ID')
    expect(
      validateGroupProviderPolicyRows([{ group: 'vip', mode: 'all', providers: [] }])
    ).toBeNull()
  })
})

describe('normalizeProviderIDs', () => {
  it('trims, dedupes and sorts', () => {
    expect(normalizeProviderIDs([' b ', 'a', 'b', '  '])).toEqual(['a', 'b'])
  })
})
