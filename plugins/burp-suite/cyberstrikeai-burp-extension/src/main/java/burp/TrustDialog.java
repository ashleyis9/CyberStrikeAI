package burp;

import javax.swing.*;
import java.awt.*;
import java.util.List;

/**
 * Per-node trust panel: shows trust state of each execution node and lets the user
 * turn trust on (with confirmation + TTL) or off. Trust grants a node full permissions,
 * so it is always an explicit, human-initiated action.
 */
final class TrustDialog {
    private TrustDialog() {}

    /** Preset TTLs shown in the dropdown. */
    static final class TtlOption {
        final int seconds;
        final String label;

        TtlOption(int seconds, String label) {
            this.seconds = seconds;
            this.label = label;
        }

        @Override
        public String toString() {
            return label;
        }
    }

    static final TtlOption[] TTL_OPTIONS = {
            new TtlOption(15 * 60, "15 分钟"),
            new TtlOption(60 * 60, "1 小时"),
            new TtlOption(4 * 60 * 60, "4 小时"),
            new TtlOption(8 * 60 * 60, "8 小时"),
    };

    static String describeState(CyberStrikeAIClient.ExecDevice d) {
        if (d == null) return "";
        if (!d.online) return "离线";
        if (d.trusted) {
            if (d.trustExpiresAt > 0) {
                long left = (d.trustExpiresAt - System.currentTimeMillis()) / 1000;
                return "已 TRUST（剩余约 " + Math.max(0, left / 60) + " 分钟）";
            }
            return "已 TRUST（不自动回落）";
        }
        return d.trustEligible ? "未 trust（受限）" : "不允许 trust";
    }

    static void show(Component parent, CyberStrikeAIClient client, CyberStrikeAIClient.Config cfg,
                     String token, String conversationId) {
        Window owner = parent == null ? null : SwingUtilities.getWindowAncestor(parent);
        JDialog dlg = new JDialog(owner, "执行节点 Trust 面板", Dialog.ModalityType.APPLICATION_MODAL);
        DefaultListModel<CyberStrikeAIClient.ExecDevice> model = new DefaultListModel<>();
        JList<CyberStrikeAIClient.ExecDevice> list = new JList<>(model);
        list.setSelectionMode(ListSelectionModel.SINGLE_SELECTION);
        list.setCellRenderer(new DefaultListCellRenderer() {
            @Override
            public Component getListCellRendererComponent(JList<?> l, Object v, int i, boolean sel, boolean focus) {
                super.getListCellRendererComponent(l, v, i, sel, focus);
                if (v instanceof CyberStrikeAIClient.ExecDevice) {
                    CyberStrikeAIClient.ExecDevice d = (CyberStrikeAIClient.ExecDevice) v;
                    setText(d.label + "   —   " + describeState(d));
                    if (d.trusted && !sel) setForeground(new Color(180, 40, 40));
                }
                return this;
            }
        });
        JLabel status = new JLabel(" ");
        JComboBox<TtlOption> ttlBox = new JComboBox<>(TTL_OPTIONS);
        ttlBox.setSelectedIndex(1);
        JButton onBtn = new JButton("开启 Trust…");
        JButton offBtn = new JButton("关闭 Trust");
        JButton refreshBtn = new JButton("刷新");
        JButton closeBtn = new JButton("关闭");

        Runnable refresh = () -> {
            status.setText("加载中...");
            new Thread(() -> {
                try {
                    CyberStrikeAIClient.ExecDeviceList devices = client.fetchExecDevices(cfg, token);
                    SwingUtilities.invokeLater(() -> {
                        model.clear();
                        for (CyberStrikeAIClient.ExecDevice d : devices.items) {
                            if (d.isNode()) model.addElement(d);
                        }
                        status.setText(model.isEmpty() ? "没有已注册的执行节点" : " ");
                    });
                } catch (Exception ex) {
                    SwingUtilities.invokeLater(() -> status.setText("加载失败: " + ex.getMessage()));
                }
            }, "CyberStrikeAI-TrustList").start();
        };

        java.util.function.BiConsumer<CyberStrikeAIClient.ExecDevice, Boolean> apply = (dev, on) -> {
            int ttl = ((TtlOption) ttlBox.getSelectedItem()).seconds;
            status.setText("提交中...");
            setButtons(false, onBtn, offBtn, refreshBtn);
            new Thread(() -> {
                try {
                    client.setTrust(cfg, token, dev.id, on, ttl, conversationId);
                    SwingUtilities.invokeLater(() -> setButtons(true, onBtn, offBtn, refreshBtn));
                    refresh.run();
                } catch (Exception ex) {
                    SwingUtilities.invokeLater(() -> {
                        setButtons(true, onBtn, offBtn, refreshBtn);
                        status.setText("操作失败: " + ex.getMessage());
                    });
                }
            }, "CyberStrikeAI-Trust").start();
        };

        onBtn.addActionListener(e -> {
            CyberStrikeAIClient.ExecDevice dev = list.getSelectedValue();
            if (dev == null) {
                status.setText("请先选择一个节点");
                return;
            }
            TtlOption ttl = (TtlOption) ttlBox.getSelectedItem();
            Object[] options = {"确认开启", "取消"};
            int choice = JOptionPane.showOptionDialog(dlg,
                    "危险操作：将授予节点「" + dev.label + "」完整权限（可执行任意 shell 命令）。\n"
                            + "有效期：" + ttl.label + "，到期自动回落。\n\n确定要开启 Trust 吗？",
                    "确认开启 Trust", JOptionPane.YES_NO_OPTION, JOptionPane.WARNING_MESSAGE,
                    null, options, options[1]);
            if (choice == 0) {
                apply.accept(dev, Boolean.TRUE);
            }
        });
        offBtn.addActionListener(e -> {
            CyberStrikeAIClient.ExecDevice dev = list.getSelectedValue();
            if (dev == null) {
                status.setText("请先选择一个节点");
                return;
            }
            apply.accept(dev, Boolean.FALSE);
        });
        refreshBtn.addActionListener(e -> refresh.run());
        closeBtn.addActionListener(e -> dlg.dispose());

        JPanel buttons = new JPanel(new FlowLayout(FlowLayout.LEFT, 8, 4));
        buttons.add(new JLabel("有效期"));
        buttons.add(ttlBox);
        buttons.add(onBtn);
        buttons.add(offBtn);
        buttons.add(refreshBtn);
        buttons.add(closeBtn);

        JPanel south = new JPanel(new BorderLayout());
        south.add(buttons, BorderLayout.CENTER);
        south.add(status, BorderLayout.SOUTH);
        status.setBorder(BorderFactory.createEmptyBorder(0, 10, 6, 10));

        JPanel content = new JPanel(new BorderLayout(0, 6));
        content.setBorder(BorderFactory.createEmptyBorder(8, 8, 4, 8));
        content.add(new JLabel("选择执行节点后开启/关闭 Trust（Trust = 该节点完全权限）"), BorderLayout.NORTH);
        content.add(new JScrollPane(list), BorderLayout.CENTER);
        content.add(south, BorderLayout.SOUTH);

        dlg.setContentPane(content);
        dlg.setSize(640, 360);
        dlg.setLocationRelativeTo(parent);
        refresh.run();
        dlg.setVisible(true);
    }

    private static void setButtons(boolean enabled, JButton... buttons) {
        for (JButton b : buttons) b.setEnabled(enabled);
    }
}
