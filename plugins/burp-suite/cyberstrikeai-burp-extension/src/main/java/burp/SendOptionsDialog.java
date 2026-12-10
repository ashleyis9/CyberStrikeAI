package burp;

import javax.swing.*;
import java.awt.*;
import java.util.List;

/**
 * Per-request send dialog: project, role, agent mode, and custom instruction.
 */
final class SendOptionsDialog {
    private SendOptionsDialog() {}

    static final class Result {
        final String instruction;
        final String projectId;
        final String role;
        final CyberStrikeAIClient.AgentMode agentMode;
        final String aiChannelId;
        final String reasoningMode;
        final String reasoningEffort;
        final String execDevice;

        Result(String instruction, String projectId, String role, CyberStrikeAIClient.AgentMode agentMode,
               String aiChannelId, String reasoningMode, String reasoningEffort, String execDevice) {
            this.instruction = instruction;
            this.projectId = projectId == null ? "" : projectId;
            this.role = role == null ? "" : role;
            this.agentMode = agentMode;
            this.aiChannelId = aiChannelId == null ? "" : aiChannelId;
            this.reasoningMode = reasoningMode == null ? "" : reasoningMode;
            this.reasoningEffort = reasoningEffort == null ? "" : reasoningEffort;
            this.execDevice = execDevice == null || execDevice.isEmpty() ? "auto" : execDevice;
        }
    }

    private static String lastProjectId = "";
    private static String lastRole = "";
    private static CyberStrikeAIClient.AgentMode lastAgentMode = null;
    private static String lastChannelId = "";
    private static String lastReasoningMode = "";
    private static String lastReasoningEffort = "";
    private static String lastExecDevice = "auto";

    /** Channel id most recently chosen in the send dialog ("" = server default). */
    static String lastChannelId() {
        return lastChannelId;
    }

    static Result show(
            Component parent,
            CyberStrikeAIClient client,
            CyberStrikeAIClient.Config cfg,
            String token,
            String defaultInstruction
    ) {
        CyberStrikeAIClient.AgentMode defaultMode = lastAgentMode != null
                ? lastAgentMode
                : CyberStrikeAIClient.AgentMode.SINGLE;

        JPanel panel = new JPanel(new BorderLayout(0, 10));
        panel.setBorder(BorderFactory.createEmptyBorder(4, 4, 0, 4));

        JPanel selectors = new JPanel(new GridBagLayout());
        GridBagConstraints gc = new GridBagConstraints();
        gc.insets = new Insets(4, 6, 4, 6);
        gc.fill = GridBagConstraints.HORIZONTAL;
        gc.weighty = 0;

        JComboBox<CyberStrikeAIClient.ProjectOption> projectBox = new JComboBox<>();
        projectBox.addItem(new CyberStrikeAIClient.ProjectOption("", "加载中..."));
        projectBox.setEnabled(false);

        JComboBox<CyberStrikeAIClient.RoleOption> roleBox = new JComboBox<>();
        roleBox.addItem(new CyberStrikeAIClient.RoleOption("", "加载中..."));
        roleBox.setEnabled(false);

        JComboBox<CyberStrikeAIClient.AgentMode> agentBox = new JComboBox<>(CyberStrikeAIClient.AgentMode.values());
        agentBox.setSelectedItem(defaultMode);
        agentBox.setRenderer(new DefaultListCellRenderer() {
            @Override
            public Component getListCellRendererComponent(JList<?> list, Object value, int index, boolean isSelected, boolean cellHasFocus) {
                super.getListCellRendererComponent(list, value, index, isSelected, cellHasFocus);
                if (value instanceof CyberStrikeAIClient.AgentMode) {
                    setText(((CyberStrikeAIClient.AgentMode) value).displayName);
                }
                return this;
            }
        });

        JComboBox<CyberStrikeAIClient.ChannelOption> channelBox = new JComboBox<>();
        channelBox.addItem(new CyberStrikeAIClient.ChannelOption("", "加载中..."));
        channelBox.setEnabled(false);

        JComboBox<CyberStrikeAIClient.ReasoningOption> thinkingBox = new JComboBox<>(CyberStrikeAIClient.REASONING_MODES);
        selectReasoningOption(thinkingBox, lastReasoningMode);

        JComboBox<CyberStrikeAIClient.ReasoningOption> strengthBox = new JComboBox<>(CyberStrikeAIClient.REASONING_EFFORTS);
        selectReasoningOption(strengthBox, lastReasoningEffort);

        JComboBox<CyberStrikeAIClient.ExecDevice> execBox = new JComboBox<>();
        execBox.addItem(new CyberStrikeAIClient.ExecDevice("auto", "加载中..."));
        execBox.setEnabled(false);

        // Row 0: labels — 项目 | 角色 | 对话
        gc.gridy = 0;
        gc.weightx = 1.0;

        gc.gridx = 0;
        selectors.add(new JLabel("项目"), gc);
        gc.gridx = 1;
        selectors.add(new JLabel("角色"), gc);
        gc.gridx = 2;
        selectors.add(new JLabel("对话"), gc);

        // Row 1: dropdowns
        gc.gridy = 1;

        gc.gridx = 0;
        selectors.add(projectBox, gc);
        gc.gridx = 1;
        selectors.add(roleBox, gc);
        gc.gridx = 2;
        selectors.add(agentBox, gc);

        // Row 2: labels — 渠道 | 思考 | 强度
        gc.gridy = 2;

        gc.gridx = 0;
        selectors.add(new JLabel("渠道"), gc);
        gc.gridx = 1;
        selectors.add(new JLabel("思考"), gc);
        gc.gridx = 2;
        selectors.add(new JLabel("强度"), gc);

        // Row 3: dropdowns
        gc.gridy = 3;

        gc.gridx = 0;
        selectors.add(channelBox, gc);
        gc.gridx = 1;
        selectors.add(thinkingBox, gc);
        gc.gridx = 2;
        selectors.add(strengthBox, gc);

        // Row 4: label — 执行设备 (spans full width)
        gc.gridy = 4;
        gc.gridx = 0;
        gc.gridwidth = 3;
        selectors.add(new JLabel("执行设备（VPS 大脑 / 本地节点）"), gc);

        // Row 5: exec-device dropdown (spans full width)
        gc.gridy = 5;
        gc.gridx = 0;
        gc.gridwidth = 3;
        selectors.add(execBox, gc);
        gc.gridwidth = 1;

        JTextArea editor = new JTextArea(
                defaultInstruction == null || defaultInstruction.trim().isEmpty()
                        ? HttpMessageFormatter.defaultInstruction()
                        : defaultInstruction,
                7,
                70
        );
        editor.setLineWrap(true);
        editor.setWrapStyleWord(true);
        editor.setFont(new Font(Font.SANS_SERIF, Font.PLAIN, 13));

        JPanel instructionPanel = new JPanel(new BorderLayout(0, 6));
        instructionPanel.add(new JLabel("测试指令（可针对当前流量修改）："), BorderLayout.NORTH);
        instructionPanel.add(new JScrollPane(editor), BorderLayout.CENTER);

        panel.add(selectors, BorderLayout.NORTH);
        panel.add(instructionPanel, BorderLayout.CENTER);

        Thread loader = new Thread(() -> {
            try {
                List<CyberStrikeAIClient.ProjectOption> projects = client.fetchProjects(cfg, token);
                List<CyberStrikeAIClient.RoleOption> roles = client.fetchRoles(cfg, token);
                SwingUtilities.invokeLater(() -> populateProjects(projectBox, projects, lastProjectId));
                SwingUtilities.invokeLater(() -> populateRoles(roleBox, roles, lastRole));
            } catch (Exception ex) {
                SwingUtilities.invokeLater(() -> {
                    projectBox.removeAllItems();
                    projectBox.addItem(new CyberStrikeAIClient.ProjectOption("", "(加载失败)"));
                    projectBox.setEnabled(true);
                    roleBox.removeAllItems();
                    roleBox.addItem(new CyberStrikeAIClient.RoleOption("", "默认"));
                    roleBox.setEnabled(true);
                    JOptionPane.showMessageDialog(parent,
                            "加载项目/角色失败: " + ex.getMessage(),
                            "CyberStrikeAI", JOptionPane.WARNING_MESSAGE);
                });
            }
            try {
                List<CyberStrikeAIClient.ChannelOption> channels = client.fetchAIChannels(cfg, token);
                SwingUtilities.invokeLater(() -> populateChannels(channelBox, channels, lastChannelId));
            } catch (Exception ex) {
                SwingUtilities.invokeLater(() -> {
                    channelBox.removeAllItems();
                    channelBox.addItem(new CyberStrikeAIClient.ChannelOption("", "默认"));
                    channelBox.setEnabled(true);
                });
            }
            try {
                CyberStrikeAIClient.ExecDeviceList devices = client.fetchExecDevices(cfg, token);
                // Prefer the last local choice; if none, follow the server's active device.
                String want = (lastExecDevice != null && !lastExecDevice.isEmpty()) ? lastExecDevice : devices.active;
                SwingUtilities.invokeLater(() -> populateExecDevices(execBox, devices.items, want));
            } catch (Exception ex) {
                SwingUtilities.invokeLater(() -> {
                    execBox.removeAllItems();
                    execBox.addItem(new CyberStrikeAIClient.ExecDevice("auto", "Auto（优先节点，否则 VPS）"));
                    execBox.setEnabled(true);
                });
            }
        }, "CyberStrikeAI-LoadCatalog");
        loader.start();

        int result = JOptionPane.showConfirmDialog(
                parent,
                panel,
                "发送到 CyberStrikeAI",
                JOptionPane.OK_CANCEL_OPTION,
                JOptionPane.PLAIN_MESSAGE
        );
        if (result != JOptionPane.OK_OPTION) {
            return null;
        }

        CyberStrikeAIClient.ProjectOption project = (CyberStrikeAIClient.ProjectOption) projectBox.getSelectedItem();
        CyberStrikeAIClient.RoleOption role = (CyberStrikeAIClient.RoleOption) roleBox.getSelectedItem();
        CyberStrikeAIClient.AgentMode agentMode = (CyberStrikeAIClient.AgentMode) agentBox.getSelectedItem();
        if (agentMode == null) {
            agentMode = defaultMode;
        }
        CyberStrikeAIClient.ChannelOption channel = (CyberStrikeAIClient.ChannelOption) channelBox.getSelectedItem();
        CyberStrikeAIClient.ReasoningOption thinking = (CyberStrikeAIClient.ReasoningOption) thinkingBox.getSelectedItem();
        CyberStrikeAIClient.ReasoningOption strength = (CyberStrikeAIClient.ReasoningOption) strengthBox.getSelectedItem();
        CyberStrikeAIClient.ExecDevice exec = (CyberStrikeAIClient.ExecDevice) execBox.getSelectedItem();

        String instruction = editor.getText();
        if (instruction == null || instruction.trim().isEmpty()) {
            instruction = HttpMessageFormatter.defaultInstruction();
        } else {
            instruction = instruction.trim();
        }

        lastProjectId = project != null ? project.id : "";
        lastRole = role != null ? role.name : "";
        lastAgentMode = agentMode;
        lastChannelId = channel != null ? channel.id : "";
        lastReasoningMode = thinking != null ? thinking.id : "";
        lastReasoningEffort = strength != null ? strength.id : "";
        lastExecDevice = exec != null && !exec.id.isEmpty() ? exec.id : "auto";

        return new Result(instruction, lastProjectId, lastRole, agentMode,
                lastChannelId, lastReasoningMode, lastReasoningEffort, lastExecDevice);
    }

    private static void populateProjects(JComboBox<CyberStrikeAIClient.ProjectOption> box,
                                         List<CyberStrikeAIClient.ProjectOption> items,
                                         String selectId) {
        box.removeAllItems();
        for (CyberStrikeAIClient.ProjectOption item : items) {
            box.addItem(item);
        }
        selectComboById(box, selectId);
        box.setEnabled(true);
    }

    private static void populateRoles(JComboBox<CyberStrikeAIClient.RoleOption> box,
                                      List<CyberStrikeAIClient.RoleOption> items,
                                      String selectName) {
        box.removeAllItems();
        for (CyberStrikeAIClient.RoleOption item : items) {
            box.addItem(item);
        }
        selectComboByName(box, selectName);
        box.setEnabled(true);
    }

    private static void populateChannels(JComboBox<CyberStrikeAIClient.ChannelOption> box,
                                         List<CyberStrikeAIClient.ChannelOption> items,
                                         String selectId) {
        box.removeAllItems();
        for (CyberStrikeAIClient.ChannelOption item : items) {
            box.addItem(item);
        }
        if (selectId == null) selectId = "";
        for (int i = 0; i < box.getItemCount(); i++) {
            CyberStrikeAIClient.ChannelOption item = box.getItemAt(i);
            if (item != null && selectId.equals(item.id)) {
                box.setSelectedIndex(i);
                box.setEnabled(true);
                return;
            }
        }
        box.setSelectedIndex(0);
        box.setEnabled(true);
    }

    private static void populateExecDevices(JComboBox<CyberStrikeAIClient.ExecDevice> box,
                                            List<CyberStrikeAIClient.ExecDevice> items,
                                            String selectId) {
        box.removeAllItems();
        for (CyberStrikeAIClient.ExecDevice item : items) {
            box.addItem(item);
        }
        if (selectId == null || selectId.isEmpty()) selectId = "auto";
        for (int i = 0; i < box.getItemCount(); i++) {
            CyberStrikeAIClient.ExecDevice item = box.getItemAt(i);
            if (item != null && selectId.equals(item.id)) {
                box.setSelectedIndex(i);
                box.setEnabled(true);
                return;
            }
        }
        box.setSelectedIndex(0);
        box.setEnabled(true);
    }

    private static void selectReasoningOption(JComboBox<CyberStrikeAIClient.ReasoningOption> box, String id) {
        if (id == null) id = "";
        for (int i = 0; i < box.getItemCount(); i++) {
            CyberStrikeAIClient.ReasoningOption item = box.getItemAt(i);
            if (item != null && id.equals(item.id)) {
                box.setSelectedIndex(i);
                return;
            }
        }
        box.setSelectedIndex(0);
    }

    private static void selectComboById(JComboBox<CyberStrikeAIClient.ProjectOption> box, String id) {
        if (id == null) id = "";
        for (int i = 0; i < box.getItemCount(); i++) {
            CyberStrikeAIClient.ProjectOption item = box.getItemAt(i);
            if (item != null && id.equals(item.id)) {
                box.setSelectedIndex(i);
                return;
            }
        }
        box.setSelectedIndex(0);
    }

    private static void selectComboByName(JComboBox<CyberStrikeAIClient.RoleOption> box, String name) {
        if (name == null) name = "";
        for (int i = 0; i < box.getItemCount(); i++) {
            CyberStrikeAIClient.RoleOption item = box.getItemAt(i);
            if (item != null && name.equals(item.name)) {
                box.setSelectedIndex(i);
                return;
            }
        }
        box.setSelectedIndex(0);
    }
}
