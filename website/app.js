// 使用 Clipboard API；权限不可用时选中命令，保留手动复制路径。
const status = document.querySelector("#copy-status");
const isZh = document.documentElement.lang.startsWith("zh");
const textCopy = isZh ? "复制命令" : "Copy";
const textCopied = isZh ? "已复制" : "Copied!";
const textManual = isZh ? "请手动复制" : "Copy manually";
const textSuccessMsg = isZh
  ? "内容已复制到剪贴板。"
  : "Copied to clipboard.";
const textFailMsg = isZh
  ? "无法自动复制，已选中内容，请使用系统复制快捷键。"
  : "Could not copy automatically. Content selected, please use Ctrl+C / Cmd+C.";

for (const button of document.querySelectorAll("[data-copy]")) {
  const origText = button.textContent.trim();
  button.addEventListener("click", async () => {
    const source = document.getElementById(button.dataset.copy);
    if (!source) return;
    button.disabled = true;
    try {
      await navigator.clipboard.writeText(source.textContent.trim());
      button.textContent = textCopied;
      if (status) status.textContent = textSuccessMsg;
    } catch {
      const range = document.createRange();
      range.selectNodeContents(source);
      const selection = window.getSelection();
      selection?.removeAllRanges();
      selection?.addRange(range);
      button.textContent = textManual;
      if (status) status.textContent = textFailMsg;
    } finally {
      button.disabled = false;
      window.setTimeout(() => {
        button.textContent = origText;
      }, 2500);
    }
  });
}

// Showcase Tab 切换（按容器隔离，支持多个独立 Tab 面板）
for (const showcase of document.querySelectorAll(".deploy-showcase")) {
  const tabs = Array.from(showcase.querySelectorAll(".showcase-tab"));
  const panels = Array.from(showcase.querySelectorAll(".showcase-panel"));
  if (tabs.length === 0) continue;

  tabs.forEach((tab, index) => {
    tab.addEventListener("click", () => {
      tabs.forEach((t) => {
        t.classList.remove("is-active");
        t.setAttribute("aria-selected", "false");
      });
      panels.forEach((p) => {
        p.classList.remove("is-active");
        p.hidden = true;
      });

      tab.classList.add("is-active");
      tab.setAttribute("aria-selected", "true");

      const targetId = tab.getAttribute("aria-controls");
      const targetPanel = document.getElementById(targetId);
      if (targetPanel) {
        targetPanel.classList.add("is-active");
        targetPanel.hidden = false;
      }
    });

    tab.addEventListener("keydown", (e) => {
      let targetIndex = null;
      if (e.key === "ArrowRight") {
        targetIndex = (index + 1) % tabs.length;
      } else if (e.key === "ArrowLeft") {
        targetIndex = (index - 1 + tabs.length) % tabs.length;
      } else if (e.key === "Home") {
        targetIndex = 0;
      } else if (e.key === "End") {
        targetIndex = tabs.length - 1;
      }

      if (targetIndex !== null) {
        e.preventDefault();
        tabs[targetIndex].focus();
        tabs[targetIndex].click();
      }
    });
  });
}

// 渐进增强：内容默认可见，GSAP 不可用时仍能完整阅读与复制命令。
if (window.gsap && window.ScrollTrigger) {
  gsap.registerPlugin(ScrollTrigger);
  let media;
  const startMotion = () => {
    media = gsap.matchMedia();
    media.add("(prefers-reduced-motion: no-preference)", (context) => {
      const cleanups = [];
      const entry = gsap.timeline({ defaults: { ease: "power2.out" } });
      const inkLine = document.querySelector(".construction path");
      const lineLength = inkLine.getTotalLength();
      entry.fromTo(
        inkLine,
        { strokeDasharray: lineLength, strokeDashoffset: lineLength },
        {
          strokeDashoffset: 0,
          duration: 0.8,
          clearProps: "strokeDasharray,strokeDashoffset",
        },
        0,
      );
      entry
        .from(".construction", { opacity: 0, duration: 0.5 })
        .from(
          ".dimension",
          { scaleX: 0, transformOrigin: "center", duration: 0.6 },
          0.15,
        )
        .from(".crosses", { opacity: 0, duration: 0.35 }, 0.3)
        .from(
          ".hero-copy h1 > span",
          { y: 22, opacity: 0, stagger: 0.1, duration: 0.65 },
          0.1,
        )
        .from(
          ".mascot-motion",
          { x: -65, rotation: -6, opacity: 0, duration: 0.85 },
          0.25,
        )
        .add(() => context.startCruise());
      // 命名上下文让延迟创建的巡航动画和事件动画也能随偏好切换撤销。
      context.add("startCruise", () => {
        const cruise = gsap.to(".mascot-motion", {
          y: -8,
          x: 4,
          rotation: 1.6,
          duration: 3.2,
          repeat: -1,
          yoyo: true,
          ease: "sine.inOut",
        });
        gsap.to(".construction circle", {
          rotation: 360,
          transformOrigin: "280px 214px",
          duration: 90,
          repeat: -1,
          ease: "none",
        });
        gsap.to(".crosses path", {
          opacity: 0.5,
          duration: 2.6,
          repeat: -1,
          yoyo: true,
          ease: "sine.inOut",
          stagger: 0.15,
        });
        const stage = document.querySelector(".drawing-field");
        const mascot = document.querySelector(".mascot-motion");
        context.add("moveMascot", (event) => {
          cruise.pause();
          const rect = stage.getBoundingClientRect();
          const x = (event.clientX - rect.left) / rect.width - 0.5;
          const y = (event.clientY - rect.top) / rect.height - 0.5;
          gsap.to(mascot, {
            x: x * 24,
            y: y * 16,
            rotation: x * 3.5,
            duration: 0.45,
            ease: "power2.out",
            overwrite: "auto",
          });
        });
        context.add("leaveMascot", () => {
          gsap.to(mascot, {
            x: 0,
            y: 0,
            rotation: 0,
            duration: 0.9,
            ease: "sine.out",
            overwrite: "auto",
            onComplete: () => cruise.invalidate().restart(),
          });
        });
        stage.addEventListener("mousemove", context.moveMascot);
        stage.addEventListener("mouseleave", context.leaveMascot);
        cleanups.push(() => {
          stage.removeEventListener("mousemove", context.moveMascot);
          stage.removeEventListener("mouseleave", context.leaveMascot);
        });
      });
      for (const section of document.querySelectorAll(
        ".installation, .section-heading, .step, .deploy-types, .config-reference .bark-callout, .config-reference .deploy-showcase, .closing-inner",
      )) {
        gsap.from(section, {
          y: 22,
          opacity: 0,
          duration: 0.6,
          ease: "power2.out",
          immediateRender: false,
          scrollTrigger: { trigger: section, start: "top 90%", once: true },
        });
      }
      // 流程线随原生滚动推进，无 pin、无滚轮接管；节点只表达阅读进度。
      gsap.from(".workflow-progress", {
        scaleY: 0,
        ease: "none",
        scrollTrigger: {
          trigger: ".workflow-track",
          start: "top 65%",
          end: "bottom 65%",
          scrub: 0.4,
        },
      });
      for (const step of document.querySelectorAll("[data-step]")) {
        ScrollTrigger.create({
          trigger: step,
          start: "top 65%",
          end: "bottom 65%",
          toggleClass: "is-active",
        });
      }
      return () => cleanups.forEach((cleanup) => cleanup());
    });
  };
  startMotion();
  // bfcache 恢复时重建上下文，离开页面时撤销内联动画状态与滚动监听。
  window.addEventListener("pagehide", () => {
    media?.revert();
    media = null;
  });
  window.addEventListener("pageshow", (event) => {
    if (event.persisted && !media) startMotion();
  });
  document.fonts.ready.then(() => ScrollTrigger.refresh());
}
