import { useCallback, useEffect, useRef, useState } from 'react';
import { Button, Form, Input, Select, Space, Switch, Tag, TextArea, Typography } from '@douyinfe/semi-ui';
import { IconDelete, IconEdit, IconPlus, IconRefresh, IconSearch, IconUpload } from '@douyinfe/semi-icons';
import { api } from '../../lib/http';
import { useAuth } from '../../lib/auth';
import { useT } from '../../lib/i18n';
import { useResource } from '../../components/hooks';
import { DataTable, ErrorBanner, KeyValueList, MarkdownView, PageHeader, SectionCard, StatGrid, confirmAction, toastError, toastSuccess, Drawer } from '../../components/ui';
import { formatDateTime, formatNumber } from '../../lib/format';

const { Text } = Typography;

export default function KnowledgeManagementPage() {
    const t = useT();
    const { hasPermission } = useAuth();
    const canWrite = hasPermission('knowledge:write');
    const [category, setCategory] = useState('');
    const [keyword, setKeyword] = useState('');
    const [page, setPage] = useState(1);
    const [pageSize, setPageSize] = useState(20);
    const [editor, setEditor] = useState(null);
    const [detail, setDetail] = useState(null);
    const [saving, setSaving] = useState(false);
    const [searchOpen, setSearchOpen] = useState(false);
    const [searchResult, setSearchResult] = useState(null);
    const [importOpen, setImportOpen] = useState(false);
    const [importing, setImporting] = useState(false);
    const [importCategory, setImportCategory] = useState('');
    const [importOverwrite, setImportOverwrite] = useState(false);
    const [importResult, setImportResult] = useState(null);
    const fileInputRef = useRef(null);
    const dirInputRef = useRef(null);
    const [picked, setPicked] = useState([]);

    const list = useResource(
        () => api.get('/knowledge/items', { category: category || undefined, search: keyword || undefined, limit: pageSize, offset: (page - 1) * pageSize }),
        [category, keyword, page, pageSize]
    );
    const stats = useResource(() => api.get('/knowledge/stats'), []);
    const categories = useResource(() => api.get('/knowledge/categories'), []);
    const indexStatus = useResource(() => api.get('/knowledge/index-status'), []);
    const disabled = list.data?.enabled === false;

    const items = Array.isArray(list.data?.items) ? list.data.items : [];
    const total = Number(list.data?.total || 0);
    const categoryOptions = (Array.isArray(categories.data?.categories) ? categories.data.categories : [])
        .map(item => (typeof item === 'string' ? { value: item, label: item } : { value: item.name || item.category, label: item.name || item.category }));

    const refreshAll = useCallback(() => {
        list.reload();
        stats.reload();
        indexStatus.reload();
    }, [list, stats, indexStatus]);

    const save = async () => {
        if (saving || !editor?.form) return;
        const values = await editor.form.validate().catch(() => null);
        if (!values) return;
        setSaving(true);
        try {
            const payload = { category: values.category.trim(), title: values.title.trim(), content: values.content };
            if (editor.item?.id) await api.put(`/knowledge/items/${encodeURIComponent(editor.item.id)}`, payload);
            else await api.post('/knowledge/items', payload);
            toastSuccess(editor.item?.id ? '知识项已更新' : '知识项已创建');
            setEditor(null);
            refreshAll();
        } catch (error) {
            toastError(error, '保存失败');
        } finally {
            setSaving(false);
        }
    };

    const remove = item => confirmAction({
        title: `删除知识项「${item.title}」？`,
        content: '删除后需要重新索引，且不可恢复。',
        onOk: async () => {
            await api.del(`/knowledge/items/${encodeURIComponent(item.id)}`);
            toastSuccess('已删除');
            refreshAll();
        }
    });

    const buildIndex = async full => {
        try {
            await api.post('/knowledge/index', full ? { full: true } : {});
            toastSuccess('索引任务已提交');
            indexStatus.reload();
        } catch (error) {
            toastError(error, '构建索引失败');
        }
    };

    const addPicked = (fileList, fromDir) => {
        const next = [];
        for (const file of Array.from(fileList || [])) {
            let name = file.name;
            if (fromDir && file.webkitRelativePath) {
                // 选中的文件夹视为知识库根：去掉顶层目录名，使其下一层目录成为分类。
                const parts = file.webkitRelativePath.split('/');
                name = parts.length > 1 ? parts.slice(1).join('/') : file.name;
            }
            const lower = name.toLowerCase();
            if (!lower.endsWith('.md') && !lower.endsWith('.zip')) continue;
            next.push({ file, name });
        }
        setPicked(current => [...current, ...next]);
    };

    const resetImport = () => {
        setImportOpen(false);
        setImporting(false);
        setPicked([]);
        setImportResult(null);
        setImportCategory('');
        setImportOverwrite(false);
        if (fileInputRef.current) fileInputRef.current.value = '';
        if (dirInputRef.current) dirInputRef.current.value = '';
    };

    const runImport = async () => {
        if (importing) return;
        if (picked.length === 0) {
            toastError(new Error('请先选择 .md 文件、文件夹或 zip'), '未选择文件');
            return;
        }
        setImporting(true);
        try {
            const fd = new FormData();
            for (const { file, name } of picked) fd.append('files', file, name);
            if (importCategory.trim()) fd.append('category', importCategory.trim());
            fd.append('overwrite', importOverwrite ? 'true' : 'false');
            const res = await api.post('/knowledge/import', fd, { timeout: 180000 });
            setImportResult(res?.summary || res);
            toastSuccess(res?.message || '导入完成');
            refreshAll();
        } catch (error) {
            toastError(error, '批量导入失败');
        } finally {
            setImporting(false);
        }
    };

    const runSearch = async query => {
        try {
            setSearchResult(await api.post('/knowledge/search', { query, topK: 5 }));
        } catch (error) {
            toastError(error, '检索失败');
        }
    };

    const columns = [
        { title: '标题', dataIndex: 'title', render: (value, record) => <Text strong>{value || record.filePath}</Text> },
        { title: '分类', dataIndex: 'category', width: 160, render: value => (value ? <Tag size="small">{value}</Tag> : '—') },
        { title: '更新时间', dataIndex: 'updatedAt', width: 180, render: value => formatDateTime(value) },
        {
            title: '操作', width: 150, render: (_, record) => (
                <Space>
                    <Button size="small" theme="borderless" onClick={() => setDetail(record)}>查看</Button>
                    {canWrite && <Button size="small" theme="borderless" icon={<IconEdit />} onClick={() => setEditor({ item: record, form: {} })} />}
                    {canWrite && <Button size="small" theme="borderless" type="danger" icon={<IconDelete />} onClick={() => remove(record)} />}
                </Space>
            )
        }
    ];

    return (
        <div>
            <PageHeader
                title={t('knowledge.title', null, '知识管理')}
                description="知识条目会参与智能体检索；修改后需要重建索引才能生效。"
                extra={(
                    <Space wrap>
                        <Button icon={<IconRefresh />} onClick={refreshAll}>刷新</Button>
                        {canWrite && !disabled && <Button onClick={() => buildIndex(false)}>构建索引</Button>}
                        {canWrite && !disabled && <Button onClick={() => buildIndex(true)}>全量重建</Button>}
                        {canWrite && !disabled && <Button icon={<IconUpload />} onClick={() => setImportOpen(true)}>批量导入</Button>}
                        {canWrite && !disabled && <Button theme="solid" type="primary" icon={<IconPlus />} onClick={() => setEditor({ item: null, form: {} })}>新增知识</Button>}
                    </Space>
                )}
            />
            {disabled && <Typography.Paragraph type="tertiary">{list.data.message}</Typography.Paragraph>}
            <StatGrid
                columns={4}
                metrics={[
                    { id: 'items', label: '知识条目', value: formatNumber(stats.data?.total_items || 0), loading: stats.loading },
                    { id: 'categories', label: '分类数', value: formatNumber(stats.data?.total_categories || 0), loading: stats.loading },
                    { id: 'indexed', label: '已索引', value: formatNumber(indexStatus.data?.indexed_items ?? indexStatus.data?.total_indexed ?? 0), loading: indexStatus.loading },
                    { id: 'pending', label: '待索引', value: formatNumber(indexStatus.data?.pending_items ?? 0), loading: indexStatus.loading }
                ]}
            />
            <SectionCard title="知识条目">
                <ErrorBanner error={list.error} onRetry={() => list.reload()} />
                <DataTable
                    columns={columns}
                    dataSource={items}
                    rowKey="id"
                    loading={list.loading}
                    pagination={{
                        currentPage: page,
                        pageSize,
                        total,
                        onPageChange: setPage,
                        onPageSizeChange: size => { setPageSize(size); setPage(1); }
                    }}
                    toolbar={(
                        <Space wrap>
                            <Input prefix={<IconSearch />} value={keyword} onChange={value => { setKeyword(value); setPage(1); }} placeholder="搜索标题或内容" style={{ width: 220 }} />
                            <Select
                                value={category}
                                onChange={value => { setCategory(value || ''); setPage(1); }}
                                placeholder="全部分类"
                                style={{ width: 180 }}
                                showClear
                                optionList={categoryOptions}
                            />
                            <Button disabled={disabled} onClick={() => setSearchOpen(true)}>检索测试</Button>
                        </Space>
                    )}
                />
            </SectionCard>

            <Drawer
                title={editor?.item ? '编辑知识项' : '新增知识项'}
                visible={Boolean(editor)}
                key={editor?.item?.id || 'new'}
                onCancel={() => setEditor(null)}
                onOk={save}
                confirmLoading={saving}
                width={760}
            >
                <Form
                    getFormApi={form => setEditor(current => (current ? { ...current, form } : current))}
                    initValues={editor?.item ? { category: editor.item.category, title: editor.item.title, content: editor.item.content } : {}}
                >
                    <Form.Input field="category" label="分类" rules={[{ required: true, message: '请输入分类' }]} />
                    <Form.Input field="title" label="标题" rules={[{ required: true, message: '请输入标题' }]} />
                    <Form.TextArea field="content" label="内容（Markdown）" rules={[{ required: true, message: '请输入内容' }]} autosize={{ minRows: 10, maxRows: 24 }} />
                </Form>
            </Drawer>

            <Drawer title={detail?.title || '知识项'} visible={Boolean(detail)} onCancel={() => setDetail(null)} width={640}>
                {detail && (
                    <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                        <KeyValueList items={[
                            { label: '分类', value: detail.category },
                            { label: '文件路径', value: detail.filePath },
                            { label: '创建时间', value: formatDateTime(detail.createdAt) },
                            { label: '更新时间', value: formatDateTime(detail.updatedAt) }
                        ]} />
                        <MarkdownView content={detail.content || '（内容需要打开原文查看）'} />
                    </div>
                )}
            </Drawer>

            <Drawer
                title="批量导入知识"
                visible={importOpen}
                onCancel={resetImport}
                onOk={runImport}
                confirmLoading={importing}
                okText="开始导入"
                width={720}
            >
                <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
                    <Typography.Paragraph type="tertiary" style={{ margin: 0 }}>
                        支持多选 <Text code>.md</Text> 文件、整个文件夹，或 <Text code>.zip</Text>。自动归类规则：
                        <strong>子目录名 = 分类</strong>（如 <Text code>SQL注入/报错注入.md</Text> → 分类“SQL注入”）；
                        选文件夹时，所选文件夹视为知识库根、其下一层子目录即分类；没有子目录的文件用下方默认分类。
                        导入后会自动扫描入库并排队建索引。
                    </Typography.Paragraph>

                    <Space>
                        <Button icon={<IconUpload />} onClick={() => fileInputRef.current?.click()}>选择文件(.md/.zip)</Button>
                        <Button icon={<IconUpload />} onClick={() => dirInputRef.current?.click()}>选择文件夹</Button>
                    </Space>
                    <input
                        ref={fileInputRef}
                        type="file"
                        multiple
                        accept=".md,.zip"
                        style={{ display: 'none' }}
                        onChange={e => addPicked(e.target.files, false)}
                    />
                    <input
                        ref={dirInputRef}
                        type="file"
                        webkitdirectory=""
                        directory=""
                        multiple
                        style={{ display: 'none' }}
                        onChange={e => addPicked(e.target.files, true)}
                    />

                    {picked.length > 0 && (
                        <div style={{ border: '1px solid var(--semi-color-border)', borderRadius: 8, padding: 10 }}>
                            <Space style={{ justifyContent: 'space-between', width: '100%' }}>
                                <Text strong>已选 {picked.length} 个文件</Text>
                                <Button size="small" theme="borderless" type="danger" onClick={() => setPicked([])}>清空</Button>
                            </Space>
                            <div style={{ maxHeight: 160, overflowY: 'auto', marginTop: 8 }}>
                                {picked.slice(0, 200).map((p, i) => (
                                    <div key={i} style={{ fontSize: 12, color: 'var(--semi-color-text-1)' }}>{p.name}</div>
                                ))}
                                {picked.length > 200 && <Text type="tertiary" style={{ fontSize: 12 }}>…等共 {picked.length} 个</Text>}
                            </div>
                        </div>
                    )}

                    <div>
                        <Text>默认分类（无子目录的文件归到这里，留空则“未分类”）</Text>
                        <Input value={importCategory} onChange={setImportCategory} placeholder="未分类" style={{ marginTop: 6 }} />
                    </div>
                    <Space>
                        <Switch checked={importOverwrite} onChange={setImportOverwrite} />
                        <Text>覆盖同名文件（默认关：遇到同名跳过）</Text>
                    </Space>

                    {importResult && (
                        <div style={{ border: '1px solid var(--semi-color-border)', borderRadius: 8, padding: 12 }}>
                            <Space wrap>
                                <Tag color="green">新增 {importResult.created ?? 0}</Tag>
                                <Tag color="blue">覆盖 {importResult.overwritten ?? 0}</Tag>
                                <Tag color="grey">跳过 {importResult.skipped ?? 0}</Tag>
                                <Tag color="red">失败 {importResult.failed ?? 0}</Tag>
                            </Space>
                            <div style={{ maxHeight: 220, overflowY: 'auto', marginTop: 10, display: 'flex', flexDirection: 'column', gap: 4 }}>
                                {(importResult.results || []).map((r, i) => (
                                    <div key={i} style={{ fontSize: 12 }}>
                                        <Tag size="small" color={r.status === 'failed' ? 'red' : r.status === 'skipped' ? 'grey' : 'green'}>{r.status}</Tag>
                                        <Text style={{ marginLeft: 6 }}>{r.category ? `[${r.category}] ` : ''}{r.title || r.source}</Text>
                                        {r.message && <Text type="tertiary" style={{ marginLeft: 6 }}>— {r.message}</Text>}
                                    </div>
                                ))}
                            </div>
                        </div>
                    )}
                </div>
            </Drawer>

            <Drawer title="知识检索测试" visible={searchOpen} onCancel={() => { setSearchOpen(false); setSearchResult(null); }} footer={null} width={720}>
                <Form onSubmit={({ query }) => runSearch(query)}>
                    <Form.Input field="query" label="检索语句" rules={[{ required: true, message: '请输入检索语句' }]} />
                    <Button htmlType="submit" theme="solid" type="primary">检索</Button>
                </Form>
                {searchResult && (
                    <div style={{ marginTop: 16, display: 'flex', flexDirection: 'column', gap: 8 }}>
                        {(searchResult.results || []).map((hit, index) => (
                            <div key={hit.id || index} style={{ border: '1px solid var(--semi-color-border)', borderRadius: 8, padding: 12 }}>
                                <Space>
                                    <Tag color="blue">#{index + 1}</Tag>
                                    <Text strong>{hit.item?.title || hit.title || hit.id}</Text>
                                    {hit.score !== undefined && <Text type="tertiary">相似度 {Number(hit.score).toFixed(3)}</Text>}
                                </Space>
                                <div style={{ marginTop: 8 }}>
                                    <MarkdownView content={String(hit.content || hit.item?.content || '').slice(0, 600)} />
                                </div>
                            </div>
                        ))}
                        {(searchResult.results || []).length === 0 && <Text type="tertiary">没有命中结果</Text>}
                    </div>
                )}
            </Drawer>
        </div>
    );
}
