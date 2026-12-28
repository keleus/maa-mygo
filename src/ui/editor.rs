//! The inspector keeps ordinary task options out of the advanced JSON editor.
mod lists;
mod operators;
mod specific;
use super::*;
use crate::{
    catalog::Field,
    editor::{self as options, values},
};
use serde_json::Value;
type Options = Vec<(Value, String)>;
type Tabs = &'static [(&'static str, &'static str)];

fn tabs(kind: &str) -> Tabs {
    match kind {
        "Fight" => &[
            ("作战", "stage backup_stages times series"),
            (
                "理智",
                "medicine medicine_expire_days extend_medicine stone DrGrandet",
            ),
            ("掉落", "inventory_target drops"),
            (
                "汇报",
                "report_to_penguin penguin_id report_to_yituliu yituliu_id",
            ),
        ],
        "Recruit" => &[
            (
                "招募",
                "times recruit_limit select confirm refresh force_refresh level3_recruitment_permit_reserve expedite",
            ),
            (
                "标签",
                "extra_tags_mode preserve_enabled preserve_tags prefer_enabled first_tags",
            ),
            ("时长", "set_time recruitment_time"),
            ("计算器", "@calculator"),
            (
                "汇报",
                "report_to_penguin penguin_id report_to_yituliu yituliu_id",
            ),
        ],
        "Infrast" => &[
            (
                "排班",
                "mode filename plan_index plan_by_time threshold drones replenish",
            ),
            ("设施", "facility"),
            (
                "宿舍与会客",
                "smart_rest dorm_notstationed_enabled dorm_trust_enabled reception_message_board reception_clue_exchange reception_send_clue continue_training",
            ),
            (
                "干员",
                "fiammetta_recovery_enabled fiammetta_targets use_pinus_sylvestris use_perception_information use_worldly_plight use_abyssal_hunter",
            ),
        ],
        "Mall" => &[
            (
                "信用收支",
                "visit_friends visit_friends_once credit_fight credit_fight_once formation_index shopping only_buy_discount reserve_max_credit force_shopping_if_credit_full",
            ),
            ("优先购买", "buy_first"),
            ("黑名单", "blacklist"),
        ],
        "Roguelike" => &[
            (
                "探索",
                "theme mode difficulty starts_count stop_at_final_boss stop_at_max_level start_with_seed",
            ),
            (
                "开局",
                "blackflow_flight squad roles core_char_list use_nonfriend_support",
            ),
            (
                "策略",
                "investment_enabled investments_count stop_when_investment_full investment_with_more_score refresh_trader_with_dice monthly_squad_auto_iterate monthly_squad_check_comms deep_exploration_auto_iterate find_playTime_target blackflow_strategy blackflow_cultivation_target start_with_elite_two only_start_with_elite_two collectible_mode_shopping collectible_mode_start_list use_foldartal first_floor_foldartal start_foldartal_list check_collapsal_paradigms double_check_collapsal_paradigms expected_collapsal_paradigms blackflow_start_animals blackflow_start_rewards blackflow_start_utopia blackflow_start_reward_priority",
            ),
            (
                "准备局",
                "blackflow_prep_flight collectible_mode_squad collectible_mode_roles collectible_mode_core_char_list",
            ),
        ],
        "Copilot" => &[
            ("作业", "filename loop_times use_sanity_potion"),
            (
                "编队",
                "formation formation_index assist_operbox add_trust ignore_requirements support_unit_usage support_unit_name user_additional",
            ),
        ],
        "Stock" => &[
            ("库存目标", "plans"),
            (
                "补货顺序",
                "update_depot first_only sort count_dual skip_events skip_resource",
            ),
            (
                "理智",
                "medicine medicine_expire_days extend_medicine series",
            ),
        ],
        "OperProgress" => &[("养成计划", "plans")],
        "Reclamation" => &[(
            "生息演算",
            "theme mode clear_store tools_to_craft increment_mode num_craft_batches",
        )],
        "StrongholdProtocol" => &[("卫戍协议", "mode target runs attempts")],
        "SingleStep" => &[("作业动作", "subtype details")],
        "ParadoxCopilot" => &[("悖论模拟", "filename")],
        _ => &[],
    }
}

pub(super) struct Form<'a, 'b> {
    desk: &'a mut Desktop,
    t: &'a Task,
    w: &'a mut Window,
    cx: &'a mut Context<'b, Desktop>,
    p: Palette,
}
impl Desktop {
    pub(super) fn battle_options(&mut self, w: &mut Window, cx: &mut Context<Self>) -> Div {
        let book = &self.profile().copilot;
        let task = book.configure();
        let skip_additional = book.skip_additional;
        let mut keys = Vec::new();
        if book.kind() != crate::copilot::Kind::Paradox {
            keys.push(
                if book.multi && book.kind() == crate::copilot::Kind::Normal {
                    "use_sanity_potion"
                } else {
                    "loop_times"
                },
            );
        }
        if book.kind() == crate::copilot::Kind::Normal {
            keys.extend(tabs("Copilot")[1].1.split_whitespace());
        }
        let p = self.palette;
        let mut form = Form {
            desk: self,
            t: &task,
            w,
            cx,
            p,
        };
        let mut body = col().flex_none().gap_3();
        for k in keys {
            if form.visible(k)
                && let Some(f) = catalog::spec("Copilot")
                    .unwrap()
                    .fields
                    .iter()
                    .find(|f| f.key == k)
            {
                if k == "user_additional" {
                    body = body.child(
                        row()
                            .gap_2()
                            .child(title("携带额外干员", p).flex_1())
                            .child(toggle(
                                "additional-enabled",
                                !skip_additional,
                                Act::Battle(battle::Action::Additional),
                                form.cx,
                            )),
                    );
                    if skip_additional {
                        continue;
                    }
                }
                body = body.child(form.field(f));
            }
        }
        body
    }
    pub(super) fn task_editor(&mut self, t: &Task, w: &mut Window, cx: &mut Context<Self>) -> Div {
        let p = self.palette;
        Form {
            desk: self,
            t,
            w,
            cx,
            p,
        }
        .render()
    }
}
fn hint(s: impl Into<SharedString>, p: Palette) -> Div {
    txt(s, 12., p.muted).flex_none().line_height(px(18.))
}
fn title(s: impl Into<SharedString>, p: Palette) -> Div {
    strong(s, 13., p.ink).flex_none()
}
fn card(p: Palette) -> Div {
    col().flex_none().gap_2().p_3().bg(rgb(p.tint)).rounded_lg()
}
fn chip(
    id: impl Into<String>,
    label: impl Into<SharedString>,
    selected: bool,
    act: Act,
    p: Palette,
    cx: &Context<Desktop>,
) -> Stateful<Div> {
    button(id, label, act, p, cx)
        .px_2()
        .h(px(27.))
        .rounded_md()
        .text_size(px(12.))
        .when(selected, |s| {
            s.bg(rgb(p.soft))
                .text_color(rgb(p.accent))
                .border_1()
                .border_color(rgb(p.accent))
        })
}
fn set(k: &'static str, v: impl Into<Value>) -> Act {
    Act::Edit(Edit::Set(k, v.into()))
}
fn names<'s>(it: impl IntoIterator<Item = &'s str>) -> Options {
    it.into_iter().map(|s| (json!(s), s.into())).collect()
}
fn codes(it: &[(&str, &str)]) -> Options {
    it.iter().map(|(v, s)| (json!(v), (*s).into())).collect()
}
fn numbered(it: &[(i64, &str)]) -> Options {
    it.iter().map(|(v, s)| (json!(v), (*s).into())).collect()
}

impl Form<'_, '_> {
    fn render(&mut self) -> Div {
        let p = self.p;
        let t = self.t;
        let spec = catalog::spec(&t.kind).unwrap();
        let mut pane = col().flex_none().gap_3();
        let mut sections = tabs(&t.kind);
        if t.kind == "Roguelike" && !matches!(self.mode(), 4 | 30003) {
            sections = &sections[..3];
        }
        let page = self
            .desk
            .inspector_tab
            .min(sections.len().saturating_sub(1));
        if sections.len() > 1 {
            let mut strip = row().flex_none().gap_1().p_1().rounded_lg().bg(rgb(p.tint));
            for (i, (label, _)) in sections.iter().enumerate() {
                strip = strip.child(
                    button(
                        format!("task-tab-{i}"),
                        *label,
                        Act::InspectorTab(i),
                        p,
                        self.cx,
                    )
                    .px_1()
                    .h(px(29.))
                    .flex_1()
                    .min_w_0()
                    .text_size(px(12.5))
                    .rounded_md()
                    .text_color(rgb(p.muted))
                    .when(i == page, |s| {
                        s.bg(rgb(p.card))
                            .text_color(rgb(p.accent))
                            .shadow_sm()
                            .font_weight(FontWeight::SEMIBOLD)
                    }),
                );
            }
            pane = pane.child(strip);
        }
        if let Some(s) = self.intro(page) {
            pane = pane.child(hint(s, p));
        }
        if spec.fields.is_empty() {
            return pane.child(self.empty_task());
        }
        let mut rendered = 0;
        let keys: Vec<_> = if sections.is_empty() {
            spec.fields.iter().map(|f| f.key).collect()
        } else {
            sections[page].1.split_whitespace().collect()
        };
        for k in keys {
            if k == "@calculator" {
                return pane.child(self.calculator());
            }
            if !self.visible(k) {
                continue;
            }
            if let Some(f) = spec.fields.iter().find(|f| f.key == k) {
                let element = self.field(f);
                pane = pane.child(element);
                rendered += 1;
            }
        }
        if rendered == 0 {
            pane = pane.child(hint("当前配置无需设置其他选项。", p));
        }
        pane
    }
    fn mode(&self) -> i64 {
        self.t.params["mode"].as_i64().unwrap_or_default()
    }
    fn theme(&self) -> &'static str {
        match self.t.params["theme"].as_str() {
            Some("Sami") => "Sami",
            Some("Sarkaz") => "Sarkaz",
            Some("JieGarden") => "JieGarden",
            Some("BlackFlow") => "BlackFlow",
            Some("Mizuki") => "Mizuki",
            _ => "Phantom",
        }
    }
    fn on(&self, key: &str) -> bool {
        self.t.params[key].as_bool().unwrap_or_else(|| match key {
            "preserve_enabled"
            | "prefer_enabled"
            | "monthly_squad_auto_iterate"
            | "monthly_squad_check_comms"
            | "deep_exploration_auto_iterate" => true,
            "use_foldartal" => self.mode() != 5,
            "double_check_collapsal_paradigms" | "check_collapsal_paradigms" => self.mode() == 5,
            _ => catalog::spec(&self.t.kind).unwrap().default_on(key),
        })
    }
    fn intro(&self, tab: usize) -> Option<&'static str> {
        let v = &self.t.params;
        Some(match (self.t.kind.as_str(), tab) {
            ("Recruit", 0) if v["times"] == 0 => "仅识别当前标签，不刷新、设时或确认招募。",
            ("Recruit", 0) => {
                "上限按同时进行的招募数计算。领取已完成的干员后，最多补到上限，且不超过本次招募次数。"
            }
            ("Recruit", 1) => "保留标签会阻止自动招募，优先标签只用于三星组合。",
            ("Recruit", 2) if v["times"] == 0 => "仅识别时不会更改游戏中的招募时间。",
            ("Recruit", 2) => "按系统识别出的保底星级设置时长，每次调整 10 分钟。",
            ("Recruit", 4) | ("Fight", 3) => "开启后会向所选服务上传识别数据，可随时关闭。",
            ("Infrast", 1) if self.mode() == 0 => {
                "智能排班由核心决定顺序。这里选择参与换班的设施。"
            }
            ("Infrast", 1) => "先选设施，再拖动条目或用上下箭头调整顺序。",
            ("Infrast", 0) if self.mode() == 20000 => {
                "轮换模式跳过中枢、发电站、宿舍、办公室和回收站。其他设施保留无人机等基础操作。"
            }
            ("Infrast", 3) if self.mode() != 0 => "干员组合与菲亚梅塔恢复仅在智能排班下生效。",
            ("Infrast", 2) => "只显示已启用设施的选项，可在「设施」调整。",
            ("Mall", 0) => "每日限制按配置独立记录，在当前区服凌晨 4 点重置。",
            ("Mall", 1 | 2) if v["shopping"] == false => {
                "信用购物已关闭。这里的偏好会保留，开启购物后生效。"
            }
            ("Mall", 1 | 2) => "点选商品添加。加入一份清单时，会从另一份清单中移除。",
            ("Roguelike", 1)
                if self.theme() == "BlackFlow"
                    && self.mode() == 0
                    && self.on("blackflow_flight") =>
            {
                "快速飞三层使用特勤分队、稳扎稳打和满天赋机械师。关闭后恢复原开局设置。"
            }
            ("Roguelike", 3) if self.mode() == 30003 && self.on("blackflow_prep_flight") => {
                "准备局使用特勤分队、稳扎稳打和满天赋机械师。目标局沿用「开局」配置。"
            }
            ("Roguelike", 1) if self.mode() == 6 => "月度小队使用游戏预设的职业与开局干员。",
            ("Roguelike", 1) => "按招募顺序添加，最多三名不同职业的干员。未指定时由核心选择。",
            ("Roguelike", 3) => "准备局可单独选分队和干员，留空时沿用目标局配置。",
            ("OperProgress", _) => {
                "按顺序执行养成目标，未选择的项目会跳过。实际执行将消耗游戏材料。"
            }
            ("Reclamation", _) if self.mode() == 32 => "RA-15 需要圣聆初雪完成 60 击杀。",
            ("Reclamation", _) if self.mode() == 48 => {
                "RA-4 需要筹划经营策略解锁区域，并使用维什戴尔击败首领。"
            }
            ("Award", _) => "只领取已勾选的奖励。免费单抽仅用于支持的限定卡池。",
            ("UserDataUpdate", _) => {
                "按当前区服凌晨 4 点换日。仓库与干员名册分别记录上次同步时间。"
            }
            ("StartUp", _) => "可从登录界面唤醒游戏。账号匹配只使用已在游戏内登录的账号。",
            ("VideoRecognition", _) => "选择本地作战录像离线解析，无需连接游戏。",
            ("SSSCopilot", _) => "保全派驻使用单份作业，核心 v6.23.5 尚未开放自动编队。",
            ("Stock", 1) => "按库存快照计算缺口。开启比例排序后，优先补齐完成比例最低的材料。",
            ("Fight", 1) => "理智药与源石上限为 0 时不使用。临期理智药另行计算。",
            _ => return None,
        })
    }
    fn visible(&self, k: &str) -> bool {
        let v = &self.t.params;
        let has = |room: &str| values(&v["facility"]).iter().any(|x| x == room);
        match k {
            "loop_times" if self.t.kind == "Copilot" => !crate::copilot::is_batch(self.t),
            "preserve_tags" => self.on("preserve_enabled"),
            "first_tags" => self.on("prefer_enabled"),
            "set_time" | "recruit_limit" => v["times"] != 0,
            "assist_operbox" => self.on("formation"),
            "penguin_id" => self.on("report_to_penguin"),
            "yituliu_id" => self.on("report_to_yituliu"),
            "DrGrandet" => v["stone"].as_u64().unwrap_or(0) > 0,
            "confirm" | "refresh" | "level3_recruitment_permit_reserve" | "expedite" => {
                v["times"] != 0
            }
            "force_refresh" => self.on("refresh") && v["times"] != 0,
            "recruitment_time" => self.on("set_time") && v["times"] != 0,
            "visit_friends_once" => self.on("visit_friends"),
            "credit_fight_once" => self.on("credit_fight"),
            "formation_index" if self.t.kind == "Mall" => self.on("credit_fight"),
            "only_buy_discount" | "reserve_max_credit" | "force_shopping_if_credit_full" => {
                self.on("shopping")
            }
            "formation_index"
            | "add_trust"
            | "user_additional"
            | "support_unit_usage"
            | "ignore_requirements" => self.on("formation"),
            "support_unit_name" => self.on("formation") && v["support_unit_usage"] == 2,
            "target" | "runs" | "attempts" => v["mode"] == "badge",
            "filename" if self.t.kind == "Infrast" => self.mode() == 10000,
            "plan_index" | "plan_by_time" => false,
            "threshold" => self.mode() != 20000,
            "drones" => self.mode() != 10000,
            "fiammetta_recovery_enabled"
            | "use_pinus_sylvestris"
            | "use_perception_information"
            | "use_worldly_plight"
            | "use_abyssal_hunter" => self.mode() == 0,
            "fiammetta_targets" => self.mode() == 0 && self.on("fiammetta_recovery_enabled"),
            "reception_clue_exchange" | "reception_message_board" | "reception_send_clue" => {
                has("Reception")
            }
            "smart_rest" => has("Dorm") && self.mode() == 0,
            "dorm_notstationed_enabled" | "dorm_trust_enabled" => has("Dorm"),
            "continue_training" => has("Training"),
            "clear_store" => self.mode() == 0,
            "increment_mode" | "tools_to_craft" | "num_craft_batches" => self.mode() == 1,
            "details" => v["subtype"] != "start",
            _ if self.t.kind == "Roguelike" => options::rogue_active(v, k),
            _ => true,
        }
    }
    fn field(&mut self, f: &Field) -> Div {
        let t = self.t;
        let v = &t.params;
        let k = f.key;
        let p = self.p;
        match k {
            "stage" => self.desk.stage_field(
                stages::Target::Primary,
                v[k].as_str().unwrap_or(""),
                self.w,
                self.cx,
            ),
            "backup_stages" => self.backups(),
            "drops" => self.desk.materials(t, self.w, self.cx),
            "plans" if t.kind == "Stock" => self.desk.materials(t, self.w, self.cx),
            "plans"
            | "user_additional"
            | "core_char_list"
            | "collectible_mode_core_char_list"
            | "fiammetta_targets"
            | "support_unit_name" => self.operators(f),
            "assist_operbox" => {
                let on = self.on(k);
                let mut body = col()
                    .flex_none()
                    .gap_1()
                    .child(flag(k, f.title, on, p, self.cx));
                if on {
                    let imported = self.desk.roster_source(t);
                    body = body
                        .child(self.desk.roster_choices(imported, self.cx))
                        .child(hint(self.desk.roster.note.clone(), p));
                    if !imported && !self.desk.roster.owned.is_empty() {
                        body =
                            body.child(hint("本机识别缺少专精和模组，按技能预检可能误报缺员。", p));
                    }
                }
                body
            }
            "recruitment_time" => self.recruit_time(),
            "select" | "confirm" => self.stars(f),
            "smart_rest" => col().gap_1().flex_none()
                .child(flag(k, f.title, self.on(k), p, self.cx))
                .child(hint("宿舍满员后检查未进驻干员。首个床位恢复后 1 小时内合并轮换，床位足够就提前换。需保持客户端后台运行和游戏在线。", p)),
            "threshold" => self.mood(),
            "filename" if t.kind == "Infrast" => self.shift(),
            "filename" if t.kind.contains("Copilot") => self.scripts(),
            "collectible_mode_start_list" => self.rewards(),
            "blackflow_start_rewards" => self.black_rewards(),
            "details" if v["subtype"] == "stage" => self.desk.field(
                "step-stage",
                "地图关卡",
                v[k]["stage_name"].as_str().unwrap_or(""),
                "输入地图关卡编号",
                self.w,
                self.cx,
            ),
            "details" => self.actions(),
            "params" => self.custom_params(),
            _ if f.ty == "strings" => self.strings(f),
            _ if f.ty == "bool" => flag(k, f.title, self.on(k), p, self.cx)
                .flex_none()
                .min_h(px(31.)),
            _ if let Some((opts, default)) = self.options(k) => {
                self.select(k, f.title, &v[k], default, opts)
            }
            _ if f.ty == "int" => self.number(f),
            _ => self.desk.field(
                &format!("task-{k}"),
                f.title,
                &f.display(v),
                f.hint,
                self.w,
                self.cx,
            ),
        }
    }
    fn empty_task(&self) -> Div {
        let p = self.p;
        let mut view = card(p).child(title(self.t.label(), p));
        match self.t.kind.as_str() {
            "Depot" | "OperBox" => {
                let path = home()
                    .join("results")
                    .join(self.desk.profile().id.to_string())
                    .join(format!("{}.json", self.t.kind));
                let last = std::fs::metadata(path)
                    .and_then(|m| m.modified())
                    .ok()
                    .map(|s| {
                        chrono::DateTime::<chrono::Local>::from(s)
                            .format("%m-%d %H:%M")
                            .to_string()
                    });
                view = view
                    .child(hint(
                        last.map_or(
                            "还没有识别记录，也可以在识别工具中直接运行。".into(),
                            |s| format!("上次识别  {s}"),
                        ),
                        p,
                    ))
                    .child(button(
                        "task-results",
                        "查看识别结果",
                        Act::Report(Tool::for_task(&self.t.kind)),
                        p,
                        self.cx,
                    ));
            }
            _ => view = view.child(hint("执行到本项时关闭当前配置对应的游戏客户端。", p)),
        }
        view
    }
}
