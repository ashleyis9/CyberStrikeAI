import { useEffect, useRef, useState } from 'react';
import { Banner, Button, Form, Input, List, Space, Tag, TextArea, Typography } from '@douyinfe/semi-ui';
import { IconDelete, IconPlus, IconRefresh, IconSearch, IconUpload } from '@douyinfe/semi-icons';
import { api } from '../../lib/http';
import { useAuth } from '../../lib/auth';
import { useT } from '../../lib/i18n';
import { useDebounced, useResource } from '../../components/hooks';
import { DataTable, ErrorBanner, KeyValueList, MarkdownView, PageHeader, SectionCard, confirmAction, toastError, toastSuccess, toastWarning, Drawer } from '../../components/ui';
import { formatBytes, formatDateTime } from '../../lib/format';

const { Text } = Typography;

export default function SkillsManagementPage() {
    const t = useT();
    const { hasPermission } = useAuth();
    const canWrite = hasPermission('skills:write');
    const canDelete = hasPermission('skills:delete');
    const [search, setSearch] = useState('');
    const debounced = useDebounced(search, 300);
    const [page, setPage] = useState(1);
    const [pageSize, setPageSize] = useState(20);
    const [detail, setDetail] = useState(null);
    const [editor, setEditor] = useState(null);
    const [saving, setSaving] = useState(false);
    const [importing, setImporting] = useState(false);

    const skills = useResource(
        () => api.get('/skills', { search: debounced || undefined, limit: pageSize, offset: (page - 1) * pageSize }),
        [debounced, page, pageSize]
    );
    const rows = Array.isArray(skills.data?.skills) ? skills.data.skills : [];
    const total = Number(skills.data?.total || 0);

    const save = async () => {
        if (saving || !editor?.form) return;
        const values = await editor.form.validate().catch(() => null);
        if (!values) return;
        setSaving(true);
        try {
            await api.post('/skills', {
                name: values.name.trim(),
                description: values.description.trim(),
                content: values.content
            });
            toastSuccess('技能已创建');
            setEditor(null);
            skills.reload();
        } catch (error) {
            toastError(error, '创建技能失败');
        } finally {
            setSaving(false);
        }
    };

    const remove = row => confirmAction({
        title: `删除技能「${row.name}」？`,
        content: '该技能目录及其全部文件会被移除。',
        onOk: async () => {
            await api.del(`/skills/${encodeURIComponent(row.id || row.name)}`);
            toastSuccess('已删除');
            skills.reload();
        }
    });

    const columns = [
        {
            title: '技能', dataIndex: 'name', render: (value, record) => (
                <Space vertical spacing={0} align="start">
                    <Text strong>{value || record.id}</Text>
                    <Text type="tertiary" ellipsis={{ showTooltip: true }} style={{ maxWidth: 420 }}>{record.description}</Text>
                </Space>
            )
        },
        { title: '版本', dataIndex: 'version', width: 100, render: value => value || '—' },
        { title: '文件', dataIndex: 'file_count', width: 80, render: value => String(value ?? '—') },
        { title: '大小', dataIndex: 'file_size', width: 100, render: value => formatBytes(value) },
        { title: '更新时间', dataIndex: 'mod_time', width: 170, render: value => (value ? formatDateTime(value) : '—') },
        {
            title: '操作', width: 140, render: (_, record) => (
                <Space>
                    <Button size="small" theme="borderless" onClick={() => setDetail(record)}>详情</Button>
                    {canDelete && <Button size="small" theme="borderless" type="danger" icon={<IconDelete />} onClick={() => remove(record)} />}
                </Space>
            )
        }
    ];

    return (
        <div>
            <PageHeader
                title={t('skills.managementTitle', null, '技能管理')}
                description="技能以目录形式存放在技能根目录，SKILL.md 描述触发条件与用法。"
                extra={(
                    <Space>
                        <Button icon={<IconRefresh />} onClick={() => skills.reload()} loading={skills.loading}>刷新</Button>
                        {canWrite && <Button icon={<IconUpload />} onClick={() => setImporting(true)}>上传 / 批量导入</Button>}
                        {canWrite && <Button theme="solid" type="primary" icon={<IconPlus />} onClick={() => setEditor({ form: {} })}>新建技能</Button>}
                    </Space>
                )}
            />
            <SectionCard title={`技能（${total}）`}>
                <ErrorBanner error={skills.error} onRetry={() => skills.reload()} />
                <DataTable
                    columns={columns}
                    dataSource={rows}
                    rowKey={record => record.id || record.name}
                    loading={skills.loading}
                    pagination={{
                        currentPage: page,
                        pageSize,
                        total,
                        onPageChange: setPage,
                        onPageSizeChange: size => { setPageSize(size); setPage(1); }
                    }}
                    toolbar={<Input prefix={<IconSearch />} value={search} onChange={value => { setSearch(value); setPage(1); }} placeholder="搜索技能名称或描述" style={{ width: 280 }} />}
                />
            </SectionCard>

            <Drawer title="新建技能" visible={Boolean(editor)} key="new-skill" onCancel={() => setEditor(null)} onOk={save} confirmLoading={saving} width={720}>
                <Form getFormApi={form => setEditor(current => (current ? { ...current, form } : current))}>
                    <Form.Input field="name" label="目录名" placeholder="小写字母、数字、连字符" rules={[{ required: true, message: '请输入目录名' }, { pattern: /^[a-z0-9-]+$/, message: '只允许小写字母、数字与连字符' }]} />
                    <Form.Input field="description" label="描述" rules={[{ required: true, message: '请输入描述' }]} />
                    <Form.TextArea field="content" label="SKILL.md 正文" rules={[{ required: true, message: '请输入正文' }]} autosize={{ minRows: 10, maxRows: 24 }} />
                </Form>
            </Drawer>

            <SkillImport
                visible={importing}
                onClose={() => setImporting(false)}
                onImported={() => skills.reload()}
            />

            <SkillDetail skill={detail} onClose={() => setDetail(null)} canWrite={canWrite} />
        </div>
    );
}

const STATUS_META = {
    created: { color: 'green', text: '新建' },
    overwritten: { color: 'blue', text: '已覆盖' },
    conflict: { color: 'amber', text: '冲突（已跳过）' },
    failed: { color: 'red', text: '失败' }
};

function SkillImport({ visible, onClose, onImported }) {
    const [files, setFiles] = useState([]);
    const [results, setResults] = useState(null);
    const [busy, setBusy] = useState(false);
    const fileInputRef = useRef(null);
    const dirInputRef = useRef(null);

    useEffect(() => {
        if (!visible) {
            setFiles([]);
            setResults(null);
            setBusy(false);
        }
    }, [visible]);

    const addFiles = incoming => {
        const list = Array.from(incoming || []);
        if (!list.length) return;
        setResults(null);
        setFiles(prev => {
            const seen = new Set(prev.map(f => (f.webkitRelativePath || f.name) + ':' + f.size));
            const merged = [...prev];
            for (const f of list) {
                const key = (f.webkitRelativePath || f.name) + ':' + f.size;
                if (!seen.has(key)) { merged.push(f); seen.add(key); }
            }
            return merged;
        });
    };

    const removeFile = idx => setFiles(prev => prev.filter((_, i) => i !== idx));

    const doImport = async (overwriteNames = null) => {
        if (!files.length || busy) return;
        setBusy(true);
        try {
            const fd = new FormData();
            for (const f of files) {
                fd.append('files', f, f.webkitRelativePath || f.name);
            }
            if (overwriteNames === '*') {
                fd.append('overwrite', '*');
            } else if (Array.isArray(overwriteNames) && overwriteNames.length) {
                fd.append('overwrite', overwriteNames.join(','));
            }
            const payload = await api.post('/skills/import', fd, { timeout: 180000 });
            setResults(payload || {});
            const summary = payload?.summary || {};
            if ((summary.created || 0) + (summary.overwritten || 0) > 0) {
                toastSuccess(payload?.message || '导入完成');
                onImported && onImported();
            } else if (summary.failed || summary.conflict) {
                toastWarning(payload?.message || '导入未新增技能');
            }
        } catch (error) {
            toastError(error, '导入失败');
        } finally {
            setBusy(false);
        }
    };

    const conflicts = Array.isArray(results?.results)
        ? results.results.filter(r => r.status === 'conflict').map(r => r.name)
        : [];

    const footer = (
        <Space>
            <Button onClick={onClose}>关闭</Button>
            {conflicts.length > 0 && (
                <Button type="warning" loading={busy} onClick={() => doImport(conflicts)}>
                    覆盖 {conflicts.length} 个冲突项并重导
                </Button>
            )}
            <Button theme="solid" type="primary" loading={busy} disabled={!files.length} onClick={() => doImport(null)}>
                开始导入（{files.length}）
            </Button>
        </Space>
    );

    return (
        <Drawer title="上传 / 批量导入技能" visible={visible} onCancel={onClose} width={720} footer={footer}>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                <Banner
                    type="info"
                    closable={false}
                    description={(
                        <div style={{ fontSize: 13 }}>
                            支持三种方式：①一个或多个 <b>.md</b>（每个文件即一个技能，目录名取自 front matter 的 name）；
                            ②选择<b>整个技能目录</b>（含 SKILL.md 及附属脚本/文件）；③一个 <b>.zip</b>（内含一个或多个
                            <code> 技能名/SKILL.md </code>结构）。导入前逐个校验，失败项跳过不影响其它；同名默认<b>不覆盖</b>，需确认后覆盖。
                        </div>
                    )}
                />

                <input
                    ref={fileInputRef}
                    type="file"
                    multiple
                    accept=".md,.zip"
                    style={{ display: 'none' }}
                    onChange={e => { addFiles(e.target.files); e.target.value = ''; }}
                />
                <input
                    ref={dirInputRef}
                    type="file"
                    webkitdirectory=""
                    directory=""
                    multiple
                    style={{ display: 'none' }}
                    onChange={e => { addFiles(e.target.files); e.target.value = ''; }}
                />
                <Space>
                    <Button icon={<IconUpload />} onClick={() => fileInputRef.current?.click()}>选择文件（.md / .zip）</Button>
                    <Button icon={<IconUpload />} onClick={() => dirInputRef.current?.click()}>选择技能目录</Button>
                    {files.length > 0 && <Button theme="borderless" type="tertiary" onClick={() => { setFiles([]); setResults(null); }}>清空</Button>}
                </Space>

                {files.length > 0 && (
                    <div style={{ border: '1px solid var(--semi-color-border)', borderRadius: 8, maxHeight: 220, overflow: 'auto' }}>
                        <List
                            dataSource={files}
                            renderItem={(f, idx) => (
                                <List.Item
                                    main={<Text size="small" ellipsis={{ showTooltip: true }}>{f.webkitRelativePath || f.name}</Text>}
                                    extra={(
                                        <Space>
                                            <Text type="tertiary" size="small">{formatBytes(f.size)}</Text>
                                            <Button size="small" theme="borderless" type="danger" icon={<IconDelete />} onClick={() => removeFile(idx)} />
                                        </Space>
                                    )}
                                />
                            )}
                        />
                    </div>
                )}

                {results && (
                    <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                        <Text strong>{results.message}</Text>
                        <div style={{ border: '1px solid var(--semi-color-border)', borderRadius: 8, maxHeight: 280, overflow: 'auto' }}>
                            <List
                                dataSource={Array.isArray(results.results) ? results.results : []}
                                emptyContent="无结果"
                                renderItem={r => {
                                    const meta = STATUS_META[r.status] || { color: 'grey', text: r.status };
                                    return (
                                        <List.Item
                                            main={(
                                                <Space vertical spacing={0} align="start">
                                                    <Text size="small" strong>{r.name || r.source || '—'}</Text>
                                                    {r.reason && <Text type="tertiary" size="small">{r.reason}</Text>}
                                                    {r.source && r.source !== r.name && <Text type="quaternary" size="small">来源：{r.source}</Text>}
                                                </Space>
                                            )}
                                            extra={<Tag color={meta.color}>{meta.text}</Tag>}
                                        />
                                    );
                                }}
                            />
                        </div>
                    </div>
                )}
            </div>
        </Drawer>
    );
}

function SkillDetail({ skill, onClose, canWrite }) {
    const [files, setFiles] = useState([]);
    const [activeFile, setActiveFile] = useState('');
    const [content, setContent] = useState('');
    const [loading, setLoading] = useState(false);
    const [saving, setSaving] = useState(false);

    useEffect(() => {
        if (!skill) return;
        setFiles([]);
        setActiveFile('');
        setContent('');
        api.get(`/skills/${encodeURIComponent(skill.id || skill.name)}/files`)
            .then(payload => setFiles(Array.isArray(payload?.files) ? payload.files : []))
            .catch(() => setFiles([]));
    }, [skill]);

    const openFile = async path => {
        setLoading(true);
        try {
            const payload = await api.get(`/skills/${encodeURIComponent(skill.id || skill.name)}/file`, { path });
            setActiveFile(path);
            setContent(payload?.content || '');
        } catch (error) {
            toastError(error, '读取文件失败');
        } finally {
            setLoading(false);
        }
    };

    const saveFile = async () => {
        setSaving(true);
        try {
            await api.put(`/skills/${encodeURIComponent(skill.id || skill.name)}/file`, { path: activeFile, content });
            toastSuccess('文件已保存');
        } catch (error) {
            toastError(error, '保存文件失败');
        } finally {
            setSaving(false);
        }
    };

    const fileList = files.map(item => (typeof item === 'string' ? item : item.path || item.name));

    return (
        <Drawer title={skill?.name || '技能详情'} visible={Boolean(skill)} onCancel={onClose} width={860}>
            {skill && (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                    <KeyValueList items={[
                        { label: '目录名', value: skill.id || skill.dir_name },
                        { label: '版本', value: skill.version || '—' },
                        { label: '路径', value: skill.path },
                        { label: '文件数', value: skill.file_count },
                        { label: '触发词', value: Array.isArray(skill.triggers) ? skill.triggers.join('、') : '—' },
                        { label: '标签', value: Array.isArray(skill.tags) ? skill.tags.join('、') : '—' }
                    ]} />
                    <Text type="tertiary">{skill.description}</Text>
                    <div style={{ display: 'grid', gridTemplateColumns: '220px minmax(0, 1fr)', gap: 12 }}>
                        <div style={{ border: '1px solid var(--semi-color-border)', borderRadius: 8, maxHeight: 420, overflow: 'auto' }}>
                            <List
                                dataSource={fileList}
                                renderItem={item => (
                                    <List.Item
                                        main={<Text size="small" ellipsis={{ showTooltip: true }}>{item}</Text>}
                                        onClick={() => openFile(item)}
                                        style={{ cursor: 'pointer', background: item === activeFile ? 'var(--semi-color-primary-light-default)' : undefined }}
                                    />
                                )}
                                emptyContent="暂无文件"
                            />
                        </div>
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                            <Space>
                                <Text strong>{activeFile || '选择左侧文件查看内容'}</Text>
                                {canWrite && activeFile && <Button size="small" loading={saving} onClick={saveFile}>保存</Button>}
                            </Space>
                            {activeFile
                                ? <TextArea value={content} onChange={setContent} autosize={{ minRows: 20, maxRows: 30 }} disabled={!canWrite} />
                                : <MarkdownView content={skill.description || '—'} />}
                            {loading && <Text type="tertiary">读取中…</Text>}
                        </div>
                    </div>
                </div>
            )}
        </Drawer>
    );
}
