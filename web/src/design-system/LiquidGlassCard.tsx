import { motion } from "motion/react";
import type { ReactNode } from "react";
import { SPRING_PHYSICS } from "./tokens";

interface LiquidGlassCardProps {
	children: ReactNode;
	className?: string;
	ambientColor?: string;
	interactive?: boolean;
}

export function LiquidGlassCard({
	children,
	className = "",
	ambientColor,
	interactive = false,
}: LiquidGlassCardProps) {
	return (
		<motion.div
			whileHover={interactive ? { y: -2, scale: 1.005 } : undefined}
			transition={SPRING_PHYSICS}
			className={`liquid-glass relative overflow-hidden rounded-2xl ${className}`}
			style={
				ambientColor
					? {
							boxShadow: `inset 0 1px 0 0 rgba(255,255,255,0.12), 0 18px 48px -18px ${ambientColor}`,
						}
					: undefined
			}
		>
			{ambientColor && (
				<div
					aria-hidden="true"
					className="pointer-events-none absolute -top-24 -right-24 h-56 w-56 rounded-full blur-3xl opacity-50"
					style={{ background: ambientColor }}
				/>
			)}
			<div className="relative z-10">{children}</div>
		</motion.div>
	);
}
