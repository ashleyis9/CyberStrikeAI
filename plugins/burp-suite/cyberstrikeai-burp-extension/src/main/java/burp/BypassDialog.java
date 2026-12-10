package burp;

import javax.swing.*;
import java.awt.*;
import java.util.List;

/**
 * Side-channel ("bypass") Q&A about the whole current conversation (plan A).
 * Does not touch the main run; answers are rendered with {@link MarkdownRenderer}.
 */
final class BypassDialog {
    private BypassDialog() {}

    /** Max chars of conversation text sent as context (server clips at 60000; keep the tail). */
    static final int MAX_CONTEXT_CHARS = 60000;

    static String clipTail(String s) {
        if (s == null) return "";
        return s.length() <= MAX_CONTEXT_CHARS ? s : s.substring(s.length() - MAX_CONTEXT_CHARS);
    }

    static String renderTurnsHtml(List<CyberStrikeAIClient.BypassTurn> turns) {
        StringBuilder md = new StringBuilder();
        for (CyberStrikeAIClient.BypassTurn t : turns) {
            if ("user".equals(t.role)) {
                md.append("**Q：** ").append(t.content.replace('\n', ' ')).append("\n\n");
            } else {
                md.append(t.content).append("\n\n---\n\n");
            }
        }
        return MarkdownRenderer.toHtml(md.toString());
    }

    static void show(Component parent, CyberStrikeAIClient client, CyberStrikeAIClient.Config cfg,
                     String token, String channelId, String conversationId, String title, String conversationText) {
        Window owner = parent == null ? null : SwingUtilities.getWindowAncestor(parent);
        JDialog dlg = new JDialog(owner, "旁路提问（整段对话）", Dialog.ModalityType.MODELESS);

        JEditorPane view = new JEditorPane("text/html", "");
        view.setEditable(false);
        view.putClientProperty(JEditorPane.HONOR_DISPLAY_PROPERTIES, Boolean.TRUE);
        view.setFont(new Font(Font.SANS_SERIF, Font.PLAIN, 12));
        JTextArea input = new JTextArea(3, 60);
        input.setLineWrap(true);
        input.setWrapStyleWord(true);
        JButton askBtn = new JButton("提问");
        JButton clearBtn = new JButton("清空历史");
        JLabel status = new JLabel(" ");

        java.util.function.Consumer<List<CyberStrikeAIClient.BypassTurn>> setTurns = turns -> {
            view.setText(turns.isEmpty() ? "<html><body><i>暂无旁路讨论</i></body></html>" : renderTurnsHtml(turns));
            view.setCaretPosition(view.getDocument().getLength());
        };
        setTurns.accept(new java.util.ArrayList<>());

        new Thread(() -> {
            try {
                List<CyberStrikeAIClient.BypassTurn> turns = client.fetchBypassHistory(cfg, token, conversationId);
                SwingUtilities.invokeLater(() -> setTurns.accept(turns));
            } catch (Exception ex) {
                SwingUtilities.invokeLater(() -> status.setText("历史加载失败: " + ex.getMessage()));
            }
        }, "CyberStrikeAI-BypassHistory").start();

        askBtn.addActionListener(e -> {
            String q = input.getText().trim();
            if (q.isEmpty()) return;
            askBtn.setEnabled(false);
            status.setText("思考中...");
            new Thread(() -> {
                try {
                    CyberStrikeAIClient.BypassResult r = client.askBypass(cfg, token, channelId, conversationId,
                            title, clipTail(conversationText), q);
                    SwingUtilities.invokeLater(() -> {
                        setTurns.accept(r.turns);
                        input.setText("");
                        status.setText(" ");
                        askBtn.setEnabled(true);
                    });
                } catch (Exception ex) {
                    SwingUtilities.invokeLater(() -> {
                        status.setText("提问失败: " + ex.getMessage());
                        askBtn.setEnabled(true);
                    });
                }
            }, "CyberStrikeAI-BypassAsk").start();
        });
        clearBtn.addActionListener(e -> {
            if (JOptionPane.showConfirmDialog(dlg, "清空该对话的全部旁路讨论？", "确认",
                    JOptionPane.OK_CANCEL_OPTION) != JOptionPane.OK_OPTION) return;
            new Thread(() -> {
                try {
                    client.clearBypass(cfg, token, conversationId);
                    SwingUtilities.invokeLater(() -> setTurns.accept(new java.util.ArrayList<>()));
                } catch (Exception ex) {
                    SwingUtilities.invokeLater(() -> status.setText("清空失败: " + ex.getMessage()));
                }
            }, "CyberStrikeAI-BypassClear").start();
        });

        JPanel buttons = new JPanel(new FlowLayout(FlowLayout.LEFT, 8, 2));
        buttons.add(askBtn);
        buttons.add(clearBtn);
        buttons.add(status);
        JPanel south = new JPanel(new BorderLayout(0, 4));
        south.add(new JScrollPane(input), BorderLayout.CENTER);
        south.add(buttons, BorderLayout.SOUTH);

        JPanel content = new JPanel(new BorderLayout(0, 6));
        content.setBorder(BorderFactory.createEmptyBorder(8, 8, 8, 8));
        content.add(new JScrollPane(view), BorderLayout.CENTER);
        content.add(south, BorderLayout.SOUTH);
        dlg.setContentPane(content);
        dlg.setSize(760, 560);
        dlg.setLocationRelativeTo(parent);
        dlg.setVisible(true);
    }
}
