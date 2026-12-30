import { motion } from "motion/react";
import { SPRING_PHYSICS } from "./tokens";

interface SmoothProgressRingProps {
	progress: number; // 0..100
	size?: number;
	strokeWidth?: number;
	label?: string;
	etaText?: string;
}

export function SmoothProgressRing({
	progress,
	size = 144,
	strokeWidth = 10,
	label,
	etaText,
}: SmoothProgressRingProps) {
	const clamped = Math.max(0, Math.min(100, progress));
	const radius = (size - strokeWidth) / 2;
	const circumference = 2 * Math.PI * radius;
	const offset = circumference * (1 - clamped / 100);

	return (
		<div className="relative inline-flex items-center justify-center" style={{ width: size, height: size }}>
			<svg width={size} height={size} className="-rotate-90">
				<defs>
					<linearGradient id="vcRingGrad" x1="0%" y1="0%" x2="100%" y2="100%">
						<stop offset="0%" stopColor="#38bdf8" />
						<stop offset="50%" stopColor="#818cf8" />
						<stop offset="100%" stopColor="#34d399" />
					</linearGradient>
				</defs>
				<circle
					cx={size / 2}
					cy={size / 2}
					r={radius}
					fill="none"
					stroke="rgba(255,255,255,0.08)"
					strokeWidth={strokeWidth}
				/>
				<motion.circle
					cx={size / 2}
					cy={size / 2}
					r={radius}
					fill="none"
					stroke="url(#vcRingGrad)"
					strokeWidth={strokeWidth}
					strokeLinecap="round"
					strokeDasharray={circumference}
					animate={{ strokeDashoffset: offset }}
					transition={SPRING_PHYSICS}
				/>
			</svg>
			<div className="absolute inset-0 flex flex-col items-center justify-center text-center">
				<span className="text-3xl font-semibold tracking-tight tabular-nums">
					{Math.round(clamped)}%
				</span>
				{label && <span className="mt-0.5 text-xs text-slate-400">{label}</span>}
				{etaText && <span className="mt-0.5 text-[11px] text-sky-400 tabular-nums">{etaText}</span>}
			</div>
		</div>
	);
}
