import React, { useEffect, useState, useMemo } from 'react'
import { Card, Row, Col, Statistic, Table, Tag, Empty } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { BarChart, Bar, XAxis, YAxis, CartesianGrid, Tooltip, ResponsiveContainer } from 'recharts'
import axios from 'axios'

interface TokenUsageItem {
  path: string
  model: string
  provider: string
  type: string
  client: string
  tokens: number
}

interface CostUsageItem {
  path: string
  model: string
  provider: string
  type: string
  client: string
  cost_usd: number
}

interface RateLimitClientUsage {
  client: string
  count: number
  limit: number
  remaining: number
  resets_in_seconds: number
}

interface RateLimitRejectionItem {
  path: string
  client: string
  count: number
}

interface UsageResponse {
  tokens: TokenUsageItem[]
  costs: CostUsageItem[]
  total_tokens: number
  total_cost_usd: number
  total_rejections: number
  rate_limit: {
    default_requests_per_minute: number
    window_seconds: number
    clients: RateLimitClientUsage[]
  }
  rejections: RateLimitRejectionItem[]
}

const Usage: React.FC = () => {
  const [data, setData] = useState<UsageResponse | null>(null)
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    fetchData()
    const interval = setInterval(fetchData, 30000)
    return () => clearInterval(interval)
  }, [])

  const fetchData = async () => {
    try {
      const res = await axios.get('/api/v1/usage')
      setData(res.data)
    } catch (error) {
      console.error('Failed to fetch usage data:', error)
    } finally {
      setLoading(false)
    }
  }

  // 按客户端汇总 token 用量
  // 注意：useMemo 必须在提前 return 之前调用，否则两次渲染的 hook 数量不一致，React 会直接抛错白屏。
  const clientSummary = useMemo(() => {
    if (!data) return []
    const map = new Map<string, number>()
    for (const item of data.tokens) {
      map.set(item.client, (map.get(item.client) || 0) + item.tokens)
    }
    return Array.from(map.entries())
      .map(([client, tokens]) => ({ client, tokens }))
      .sort((a, b) => b.tokens - a.tokens)
  }, [data])

  // 按模型汇总成本
  const costData = useMemo(() => {
    if (!data) return []
    const map = new Map<string, number>()
    for (const item of data.costs) {
      map.set(item.model, (map.get(item.model) || 0) + item.cost_usd)
    }
    return Array.from(map.entries()).map(([model, cost_usd]) => ({ model, cost_usd }))
  }, [data])

  if (!data) return <div>Loading...</div>

  const tokenColumns: ColumnsType<TokenUsageItem> = [
    { title: '客户端', dataIndex: 'client', key: 'client', width: 140 },
    { title: '模型', dataIndex: 'model', key: 'model', width: 160 },
    { title: '提供商', dataIndex: 'provider', key: 'provider', width: 120 },
    { title: '类型', dataIndex: 'type', key: 'type', width: 120 },
    { title: '路径', dataIndex: 'path', key: 'path', ellipsis: true },
    {
      title: 'Tokens',
      dataIndex: 'tokens',
      key: 'tokens',
      width: 120,
      defaultSortOrder: 'descend',
      sorter: (a, b) => a.tokens - b.tokens,
      render: (tokens) => Number(tokens).toLocaleString(),
    },
  ]

  const clientSummaryColumns: ColumnsType<{ client: string; tokens: number }> = [
    { title: '客户端', dataIndex: 'client', key: 'client' },
    {
      title: 'Token数',
      dataIndex: 'tokens',
      key: 'tokens',
      defaultSortOrder: 'descend',
      sorter: (a, b) => a.tokens - b.tokens,
      render: (tokens) => Number(tokens).toLocaleString(),
    },
  ]

  const rateLimitColumns: ColumnsType<RateLimitClientUsage> = [
    { title: '客户端', dataIndex: 'client', key: 'client', width: 160 },
    { title: '当前计数', dataIndex: 'count', key: 'count', width: 100 },
    {
      title: '限额',
      dataIndex: 'limit',
      key: 'limit',
      width: 100,
      render: (limit: number) => (limit <= 0 ? '不限' : limit),
    },
    {
      title: '剩余',
      dataIndex: 'remaining',
      key: 'remaining',
      width: 100,
      render: (remaining: number) => (remaining < 0 ? '-' : remaining),
    },
    {
      title: '重置倒计时',
      dataIndex: 'resets_in_seconds',
      key: 'resets_in_seconds',
      width: 120,
      render: (seconds: number) => `${seconds}s`,
    },
    {
      title: '状态',
      key: 'status',
      width: 100,
      render: (_, record) => {
        if (record.limit <= 0) return <Tag>不限流</Tag>
        if (record.count >= record.limit) return <Tag color="red">已超限</Tag>
        return <Tag color="green">正常</Tag>
      },
    },
  ]

  const rejectionColumns: ColumnsType<RateLimitRejectionItem> = [
    { title: '路径', dataIndex: 'path', key: 'path', ellipsis: true },
    { title: '客户端', dataIndex: 'client', key: 'client', width: 160 },
    { title: '次数', dataIndex: 'count', key: 'count', width: 100 },
  ]

  return (
    <div>
      <h2>流量管控</h2>

      <Row gutter={[16, 16]} style={{ marginTop: 24 }}>
        <Col span={6}>
          <Card>
            <Statistic
              title="总Token"
              value={data.total_tokens}
              formatter={(value) => Number(value).toLocaleString()}
            />
          </Card>
        </Col>
        <Col span={6}>
          <Card>
            <Statistic title="总成本 (USD)" value={data.total_cost_usd} precision={2} prefix="$" />
          </Card>
        </Col>
        <Col span={6}>
          <Card>
            <Statistic
              title="限流拒绝次数"
              value={data.total_rejections}
              valueStyle={{ color: data.total_rejections > 0 ? '#cf1322' : undefined }}
            />
          </Card>
        </Col>
        <Col span={6}>
          <Card>
            <Statistic
              title="默认限流 (每分钟)"
              value={data.rate_limit.default_requests_per_minute}
              formatter={(value) => (Number(value) === 0 ? '禁用' : Number(value).toLocaleString())}
            />
          </Card>
        </Col>
      </Row>

      <Row gutter={[16, 16]} style={{ marginTop: 16 }}>
        <Col span={12}>
          <Card title="成本分布 (USD)">
            <ResponsiveContainer width="100%" height={300}>
              <BarChart data={costData}>
                <CartesianGrid strokeDasharray="3 3" />
                <XAxis dataKey="model" />
                <YAxis />
                <Tooltip />
                <Bar dataKey="cost_usd" fill="#1890ff" />
              </BarChart>
            </ResponsiveContainer>
          </Card>
        </Col>
        <Col span={12}>
          <Card title="按客户端汇总">
            <Table
              columns={clientSummaryColumns}
              dataSource={clientSummary}
              rowKey="client"
              loading={loading}
              pagination={{ pageSize: 8 }}
              size="small"
            />
          </Card>
        </Col>
      </Row>

      <Row gutter={[16, 16]} style={{ marginTop: 16 }}>
        <Col span={24}>
          <Card title="Token 用量明细">
            <Table
              columns={tokenColumns}
              dataSource={data.tokens}
              rowKey={(record) => `${record.client}-${record.model}-${record.provider}-${record.type}-${record.path}`}
              loading={loading}
              pagination={{ pageSize: 10 }}
              size="small"
            />
          </Card>
        </Col>
      </Row>

      <Row gutter={[16, 16]} style={{ marginTop: 16 }}>
        <Col span={12}>
          <Card title="限流实时状态">
            {data.rate_limit.clients.length === 0 ? (
              <Empty description="当前窗口内暂无请求" />
            ) : (
              <Table
                columns={rateLimitColumns}
                dataSource={data.rate_limit.clients}
                rowKey="client"
                loading={loading}
                pagination={false}
                size="small"
              />
            )}
          </Card>
        </Col>
        <Col span={12}>
          <Card title="限流拒绝记录">
            {data.rejections.length === 0 ? (
              <Empty description="暂无拒绝记录" />
            ) : (
              <Table
                columns={rejectionColumns}
                dataSource={data.rejections}
                rowKey={(record) => `${record.client}-${record.path}`}
                loading={loading}
                pagination={{ pageSize: 8 }}
                size="small"
              />
            )}
          </Card>
        </Col>
      </Row>
    </div>
  )
}

export default Usage
